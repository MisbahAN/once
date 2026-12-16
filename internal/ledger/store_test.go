package ledger

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/MisbahAN/once/internal/mongotest"
)

// fakeClock is a settable clock shared by a store and its test.
type fakeClock struct{ t atomic.Int64 }

func newFakeClock() *fakeClock {
	c := &fakeClock{}
	c.t.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	return c
}

func (c *fakeClock) Now() time.Time          { return time.UnixMilli(c.t.Load()).UTC() }
func (c *fakeClock) Advance(d time.Duration) { c.t.Add(d.Milliseconds()) }

// storeFactory builds an empty store reading from clock.
type storeFactory func(t *testing.T, clock *fakeClock) Store

// runStoreSuite checks the fencing contract every Store must keep.
func runStoreSuite(t *testing.T, newStore storeFactory) {
	tests := []struct {
		name string
		fn   func(t *testing.T, s Store, clock *fakeClock)
	}{
		{"ensure action is idempotent", testEnsureIdempotent},
		{"transition is fenced on state", testFencedOnState},
		{"transition is fenced on lease holder", testFencedOnLease},
		{"illegal edge is refused", testBadMove},
		{"only one concurrent winner", testOneWinner},
		{"claim waits for the lease", testClaim},
		{"attempts are bounded", testAttempts},
		{"in-tx hook rolls back with the move", testInTx},
		{"due lists expired in-flight actions", testDue},
		{"adapt needs unknown and the lease", testAdapt},
		{"campaign lifecycle", testCampaign},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := newFakeClock()
			tt.fn(t, newStore(t, clock), clock)
		})
	}
}

func TestMemoryStore(t *testing.T) {
	runStoreSuite(t, func(_ *testing.T, clock *fakeClock) Store { return NewMemory(clock.Now) })
}

var ctx = context.Background()

func seedAction(t *testing.T, s Store) Action {
	t.Helper()
	a := Action{ID: ActionID("c1", "step", ""), CampaignID: "c1", StepID: "step", Adapter: "iam", Operation: "create_key", Inputs: Doc{"user": "deploy"}}
	if err := s.EnsureAction(ctx, a); err != nil {
		t.Fatal(err)
	}
	return a
}

func mustMove(t *testing.T, s Store, id string, from, to State, p Patch) Action {
	t.Helper()
	a, err := s.Transition(ctx, id, from, to, p)
	if err != nil {
		t.Fatalf("%s -> %s: %v", from, to, err)
	}
	return a
}

func testEnsureIdempotent(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	if err := s.EnsureAction(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := s.Action(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Sent || got.Inputs["user"] != "deploy" {
		t.Fatalf("second ensure reset the action: %+v", got)
	}
	all, _ := s.Actions(ctx, "c1")
	if len(all) != 1 {
		t.Fatalf("got %d actions, want 1", len(all))
	}
}

func testFencedOnState(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	got := mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second, Reason: "executing"})
	if got.LeaseHolder != "w1" || got.Attempts != 1 {
		t.Fatalf("lease not taken: %+v", got)
	}
	if _, err := s.Transition(ctx, a.ID, Intended, Sent, Patch{Worker: "w2", Lease: time.Second}); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("stale move: got %v, want ErrFenceLost", err)
	}
	result := Doc{"keyId": "AKIA1", "n": 2, "repos": []any{"api", Doc{"name": "web"}}}
	got = mustMove(t, s, a.ID, Sent, Receipt, Patch{Worker: "w1", Result: result})
	if !reflect.DeepEqual(got.Result, result) || len(got.History) != 2 {
		t.Fatalf("patch not applied: %#v", got.Result)
	}
	if reread, _ := s.Action(ctx, a.ID); !reflect.DeepEqual(reread.Result, result) {
		t.Fatalf("result did not round-trip: %#v", reread.Result)
	}
	if _, err := s.Transition(ctx, "act_missing", Intended, Sent, Patch{Worker: "w1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing action: got %v, want ErrNotFound", err)
	}
}

func testFencedOnLease(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	if _, err := s.Transition(ctx, a.ID, Sent, Receipt, Patch{Worker: "w2"}); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("non-holder moved the action: %v", err)
	}
}

func testBadMove(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	if _, err := s.Transition(ctx, a.ID, Intended, Verified, Patch{Worker: "w1"}); !errors.Is(err, ErrBadMove) {
		t.Fatalf("got %v, want ErrBadMove", err)
	}
}

func testOneWinner(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Transition(ctx, a.ID, Intended, Sent, Patch{Worker: string(rune('a' + i)), Lease: time.Second})
			switch {
			case err == nil:
				wins.Add(1)
			case !errors.Is(err, ErrFenceLost):
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d workers won the fence, want 1", wins.Load())
	}
}

func testClaim(t *testing.T, s Store, clock *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: 15 * time.Second})
	if _, err := s.Claim(ctx, a.ID, Intended, "w2", time.Second); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("claim on a resting state: got %v, want ErrFenceLost", err)
	}
	if _, err := s.Claim(ctx, a.ID, Sent, "w2", 15*time.Second); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("claim under a live lease: got %v, want ErrLeaseHeld", err)
	}
	if _, err := s.Claim(ctx, a.ID, Sent, "w1", 15*time.Second); err != nil {
		t.Fatalf("holder could not renew: %v", err)
	}
	clock.Advance(16 * time.Second)
	if _, err := s.Claim(ctx, a.ID, Receipt, "w2", time.Second); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("claim on the wrong state: got %v, want ErrFenceLost", err)
	}
	got, err := s.Claim(ctx, a.ID, Sent, "w2", 15*time.Second)
	if err != nil {
		t.Fatalf("claim after expiry: %v", err)
	}
	if got.LeaseHolder != "w2" || !got.DeadlineAt.Equal(clock.Now().Add(15*time.Second)) {
		t.Fatalf("lease not moved: %+v", got)
	}
	if _, err := s.Transition(ctx, a.ID, Sent, Receipt, Patch{Worker: "w1"}); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("old holder still moves the action: %v", err)
	}
	if _, err := s.Claim(ctx, a.ID, Sent, "w3", time.Second); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("second claimer took a live lease: %v", err)
	}
}

func testAttempts(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	if _, err := s.BeginAttempt(ctx, a.ID, "w2", 3, time.Second); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("non-holder attempt: %v", err)
	}
	for want := 2; want <= 3; want++ {
		got, err := s.BeginAttempt(ctx, a.ID, "w1", 3, time.Second)
		if err != nil || got.Attempts != want {
			t.Fatalf("attempt %d: %+v, %v", want, got.Attempts, err)
		}
	}
	if _, err := s.BeginAttempt(ctx, a.ID, "w1", 3, time.Second); !errors.Is(err, ErrExhausted) {
		t.Fatalf("got %v, want ErrExhausted", err)
	}
}

func testInTx(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	mustMove(t, s, a.ID, Sent, Receipt, Patch{Worker: "w1"})
	boom := errors.New("boom")
	if _, err := s.Transition(ctx, a.ID, Receipt, Verified, Patch{Worker: "w1", InTx: func(context.Context) error { return boom }}); !errors.Is(err, boom) {
		t.Fatalf("got %v, want the hook error", err)
	}
	if got, _ := s.Action(ctx, a.ID); got.State != Receipt {
		t.Fatalf("move applied despite hook error: %s", got.State)
	}
	ran := false
	mustMove(t, s, a.ID, Receipt, Verified, Patch{Worker: "w1", InTx: func(context.Context) error { ran = true; return nil }})
	if !ran {
		t.Fatal("hook did not run")
	}
}

func testDue(t *testing.T, s Store, clock *fakeClock) {
	a := seedAction(t, s)
	b := Action{ID: ActionID("c1", "other", ""), CampaignID: "c1", StepID: "other", Adapter: "iam", Operation: "revoke_key"}
	if err := s.EnsureAction(ctx, b); err != nil {
		t.Fatal(err)
	}
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	due, err := s.Due(ctx, clock.Now(), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("live lease reported due: %v %v", due, err)
	}
	clock.Advance(2 * time.Second)
	due, _ = s.Due(ctx, clock.Now(), 10)
	if len(due) != 1 || due[0].ID != a.ID {
		t.Fatalf("got %v, want only %s", due, a.ID)
	}
}

func testAdapt(t *testing.T, s Store, _ *fakeClock) {
	a := seedAction(t, s)
	mustMove(t, s, a.ID, Intended, Sent, Patch{Worker: "w1", Lease: time.Second})
	if _, err := s.Adapt(ctx, a.ID, "w1", Doc{"field": "conclusion"}); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("adapt outside unknown: %v", err)
	}
	mustMove(t, s, a.ID, Sent, Receipt, Patch{Worker: "w1"})
	mustMove(t, s, a.ID, Receipt, Unknown, Patch{Worker: "w1", Observed: Doc{"conclusion": "success"}})
	got, err := s.Adapt(ctx, a.ID, "w1", Doc{"field": "conclusion"})
	if err != nil || got.Adaptation["field"] != "conclusion" || got.State != Unknown {
		t.Fatalf("adapt: %+v %v", got, err)
	}
}

func testCampaign(t *testing.T, s Store, _ *fakeClock) {
	c := Campaign{ID: "c1", Sandbox: "sb", Playbook: "rotate", Trigger: Doc{"accessKeyId": "AKIA"}}
	if err := s.CreateCampaign(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateCampaign(ctx, c); err == nil {
		t.Fatal("duplicate campaign accepted")
	}
	if err := s.SetChaos(ctx, "c1", Chaos{CrashAt: "sent_before_receipt"}); err != nil {
		t.Fatal(err)
	}
	for range maxEvents + 5 {
		if err := s.AppendEvent(ctx, "c1", Event{Worker: "worker-1", Text: "claimed"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Campaign(ctx, "c1")
	if err != nil || got.Status != Running || got.Chaos.CrashAt == "" || len(got.Events) != maxEvents {
		t.Fatalf("campaign: %+v %v", got, err)
	}
	if err := s.FinishCampaign(ctx, "c1", Done); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishCampaign(ctx, "c1", Halted); !errors.Is(err, ErrFenceLost) {
		t.Fatalf("finished twice: %v", err)
	}
	list, _ := s.Campaigns(ctx, "sb")
	if len(list) != 1 || list[0].Status != Done {
		t.Fatalf("campaigns: %+v", list)
	}
	if _, err := s.Campaign(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestMongoStore(t *testing.T) {
	runStoreSuite(t, func(t *testing.T, clock *fakeClock) Store {
		s := NewMongo(mongotest.DB(t), clock.Now)
		if err := s.EnsureIndexes(ctx); err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// A zero expiry must not be stored: the TTL monitor would delete the campaign within a minute.
func TestMongoCampaignWithoutExpiryNeverExpires(t *testing.T) {
	db := mongotest.DB(t)
	s := NewMongo(db, newFakeClock().Now)
	if err := s.CreateCampaign(ctx, Campaign{ID: "c1", Sandbox: "sb"}); err != nil {
		t.Fatal(err)
	}
	n, err := db.Collection("campaigns").CountDocuments(ctx, bson.M{"_id": "c1", "expiresAt": bson.M{"$exists": true}})
	if err != nil || n != 0 {
		t.Fatalf("stored expiresAt on %d campaigns, %v", n, err)
	}
}
