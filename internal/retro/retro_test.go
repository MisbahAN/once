package retro

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
)

var facts = []Fact{
	{Action: "act_a", Step: "create_key", Reached: ledger.Verified, Attempts: 1},
	{Action: "act_b", Step: "update_secret", Item: "api", Reached: ledger.Verified, Attempts: 2, Recovered: true},
	{Action: "act_c", Step: "check_ci", Reached: ledger.Verified, Attempts: 1, Adapted: true},
	{Action: "act_d", Step: "revoke_key", Reached: ledger.Failed, Attempts: 1},
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		kind    string
		actions []string
		ok      bool
	}{
		{"verified", []string{"act_a"}, true},
		{"recovered", []string{"act_b"}, true},
		{"recovered", []string{"act_a"}, false},
		{"adapted", []string{"act_c"}, true},
		{"adapted", []string{"act_a"}, false},
		{"failed", []string{"act_d"}, true},
		{"failed", []string{"act_a", "act_d"}, true},
		{"failed", []string{"act_a"}, false},
		{"retried", []string{"act_b"}, true},
		{"retried", []string{"act_a"}, false},
		{"other", nil, false},
		{"other", []string{"act_zzz"}, false},
		{"other", []string{"act_a"}, true},
		{"magic", []string{"act_a"}, false},
	} {
		got := Check(Claim{Kind: c.kind, Actions: c.actions}, facts)
		if got.Supported != c.ok || (got.Problem == "") != c.ok {
			t.Errorf("%s %v: %+v", c.kind, c.actions, got)
		}
	}
}

type canned struct {
	out ledger.Doc
	err error
}

func (c canned) Complete(context.Context, model.Request) (model.Response, error) {
	return model.Response{Output: c.out, Source: model.Recorded}, c.err
}

func campaign(t *testing.T) ledger.Store {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := ledger.NewMemory(clock)
	if err := s.CreateCampaign(ctx, ledger.Campaign{ID: "camp_1", Playbook: "p"}); err != nil {
		t.Fatal(err)
	}
	a := ledger.Action{ID: ledger.ActionID("camp_1", "create_key", ""), CampaignID: "camp_1", StepID: "create_key", Adapter: "iam", Operation: "create_key", State: ledger.Intended}
	if err := s.EnsureAction(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, a.ID, ledger.Intended, ledger.Sent, ledger.Patch{Worker: "w1", Lease: time.Second}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if _, err := s.Claim(ctx, a.ID, ledger.Sent, "w2", time.Second); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWrite(t *testing.T) {
	ctx := context.Background()
	s := campaign(t)
	fs, err := Facts(ctx, s, "camp_1", nil)
	if err != nil || len(fs) != 1 || !fs[0].Recovered || fs[0].Reached != ledger.Sent {
		t.Fatalf("facts %+v %v", fs, err)
	}
	id := fs[0].Action
	r, err := Write(ctx, s, canned{out: ledger.Doc{"summary": "s", "claims": []any{
		map[string]any{"text": "w2 recovered the key after a crash", "kind": "recovered", "actions": []any{id}},
		map[string]any{"text": "the key was verified", "kind": "verified", "actions": []any{id}},
	}}}, "camp_1", nil)
	if err != nil || r.Summary != "s" || r.Source != model.Recorded || len(r.Claims) != 2 {
		t.Fatalf("retro %+v %v", r, err)
	}
	if !r.Claims[0].Supported || r.Claims[1].Supported {
		t.Fatalf("claims %+v", r.Claims)
	}
	r, err = Write(ctx, s, canned{out: ledger.Doc{"summary": "s", "claims": []any{
		map[string]any{"text": "a1 recovered", "kind": "recovered", "actions": []any{"a1"}},
	}}}, "camp_1", nil)
	if err != nil || !r.Claims[0].Supported || r.Claims[0].Actions[0] != id || r.Claims[0].Text != id+" recovered" {
		t.Fatalf("alias a1 not mapped to %s: %+v %v", id, r.Claims, err)
	}
	r, err = Write(ctx, s, canned{err: model.ErrNoRecording}, "camp_1", nil)
	if err != nil || r.Note == "" || len(r.Facts) != 1 {
		t.Fatalf("no recording: %+v %v", r, err)
	}
	if _, err := Write(ctx, s, canned{err: errors.New("boom")}, "camp_1", nil); err == nil {
		t.Fatal("model error swallowed")
	}
	if _, err := Write(ctx, s, canned{}, "camp_nope", nil); err == nil {
		t.Fatal("missing campaign accepted")
	}
}
