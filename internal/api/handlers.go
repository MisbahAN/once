package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/naive"
	"github.com/MisbahAN/once/internal/retro"
	"github.com/MisbahAN/once/internal/world"
)

// getPlaybook returns a playbook's steps in run order, for drawing its DAG.
func (s *server) getPlaybook(w http.ResponseWriter, r *http.Request) {
	pb, ok := s.Playbooks[r.PathValue("name")]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such playbook"})
		return
	}
	steps := make([]any, 0, len(pb.Steps))
	for _, id := range pb.Order() {
		st := pb.Step(id)
		steps = append(steps, map[string]any{"id": st.ID, "adapter": st.Adapter, "operation": st.Operation, "dependsOn": st.DependsOn, "fanOut": st.FanOut != nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": pb.Name, "steps": steps})
}

func (s *server) getSandbox(w http.ResponseWriter, r *http.Request, sb string) error {
	wd, err := s.Worlds.Load(r.Context(), sb)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"sandbox": sb, "world": wd})
	return nil
}

func (s *server) resetSandbox(w http.ResponseWriter, r *http.Request, sb string) error {
	if err := s.seed(r.Context(), sb); err != nil {
		return err
	}
	return s.getSandbox(w, r, sb)
}

func (s *server) listCampaigns(w http.ResponseWriter, r *http.Request, sb string) error {
	list, err := s.Ledger.Campaigns(r.Context(), sb)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"campaigns": list})
	return nil
}

// triggers are the only campaigns a visitor can start.
var triggers = map[string]func() ledger.Doc{"rotate": world.RotateTrigger, "fix": world.FixTrigger}

func (s *server) createCampaign(w http.ResponseWriter, r *http.Request, sb string) error {
	var body struct {
		Playbook string `json:"playbook"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	trigger, ok := triggers[body.Playbook]
	if !ok {
		return fail(http.StatusBadRequest, "playbook must be rotate or fix")
	}
	ctx := r.Context()
	list, err := s.Ledger.Campaigns(ctx, sb)
	if err != nil {
		return err
	}
	running := 0
	for _, c := range list {
		if c.Status == ledger.Running {
			running++
		}
	}
	if running >= runningPerSandbox {
		return fail(http.StatusConflict, "this sandbox already has campaigns running; let one finish")
	}
	// A window, not a total, so a visitor is never stuck: reset reseeds the world but keeps the ledger.
	if err := s.Limiter.Allow(ctx, "camp:"+sb, campaignsPerHour, time.Hour); err != nil {
		return err
	}
	c := ledger.Campaign{ID: newID("camp_", 6), Sandbox: sb, Playbook: body.Playbook, Trigger: trigger(), ExpiresAt: s.Now().Add(s.TTL)}
	if err := s.Ledger.CreateCampaign(ctx, c); err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": c.ID})
	return nil
}

var campaignID = regexp.MustCompile(`^camp_[0-9a-f]{12}$`)

// campaignHandler is an endpoint on one campaign the visitor owns.
type campaignHandler func(w http.ResponseWriter, r *http.Request, sb string, c ledger.Campaign) error

// campaign loads the campaign in the path, answering 404 for another sandbox's.
func (s *server) campaign(h campaignHandler) handler {
	return func(w http.ResponseWriter, r *http.Request, sb string) error {
		id := r.PathValue("id")
		if !campaignID.MatchString(id) {
			return fail(http.StatusNotFound, "no such campaign")
		}
		c, err := s.Ledger.Campaign(r.Context(), id)
		if errors.Is(err, ledger.ErrNotFound) || (err == nil && c.Sandbox != sb) {
			return fail(http.StatusNotFound, "no such campaign")
		}
		if err != nil {
			return err
		}
		return h(w, r, sb, c)
	}
}

// getCampaign returns the campaign, its actions, and events after ?since= (unix ms).
func (s *server) getCampaign(w http.ResponseWriter, r *http.Request, _ string, c ledger.Campaign) error {
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return fail(http.StatusBadRequest, "since must be unix milliseconds")
		}
		since = n
	}
	acts, err := s.Ledger.Actions(r.Context(), c.ID)
	if err != nil {
		return err
	}
	events := []ledger.Event{}
	for _, e := range c.Events {
		if e.At.UnixMilli() > since {
			events = append(events, e)
		}
	}
	c.Events = nil
	writeJSON(w, http.StatusOK, map[string]any{"campaign": c, "actions": acts, "events": events})
	return nil
}

// tickResult is what one disposable worker did.
type tickResult struct {
	Worker string                `json:"worker"`
	Exited int                   `json:"exited"`
	Crash  string                `json:"crash,omitempty"`
	Driven int                   `json:"driven"`
	Status ledger.CampaignStatus `json:"status"`
}

func workerName() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(900))
	return fmt.Sprintf("worker-%d", n.Int64()+100)
}

// tick runs one short-lived worker on the campaign. An armed kill makes it die
// mid-action like a SIGKILL; the next tick after the lease expires recovers.
func (s *server) tick(w http.ResponseWriter, r *http.Request, sb string, c ledger.Campaign) error {
	ctx := r.Context()
	res := tickResult{Worker: workerName(), Status: c.Status}
	if c.Status != ledger.Running {
		writeJSON(w, http.StatusOK, res)
		return nil
	}
	var plan *engine.CrashPlan
	if c.Chaos.CrashAt != "" {
		p, err := engine.ParseCrashPlan(c.Chaos.CrashAt)
		if err != nil {
			return err
		}
		plan = p
	}
	e := s.engineFor(sb, func(p engine.Point, ad, op string) {
		if plan.Hit(p, ad, op) {
			panic(engine.Crash{Point: p, Adapter: ad, Operation: op})
		}
	})
	driven, crash, err := advance(ctx, e, res.Worker, c.ID)
	res.Driven = driven
	if crash != nil {
		res.Exited, res.Crash = 137, crash.String()
		if err := s.Ledger.SetChaos(ctx, c.ID, ledger.Chaos{}); err != nil {
			return err
		}
		text := fmt.Sprintf("exited 137 (%s); its lease expires in %s and another worker takes over", crash, s.Lease)
		if err := s.Ledger.AppendEvent(ctx, c.ID, ledger.Event{At: s.Now(), Worker: res.Worker, Text: text}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, res)
		return nil
	}
	if err != nil {
		return err
	}
	cur, err := s.Ledger.Campaign(ctx, c.ID)
	if err != nil {
		return err
	}
	res.Status = cur.Status
	writeJSON(w, http.StatusOK, res)
	return nil
}

// advance runs Advance, turning an injected crash back into a value.
func advance(ctx context.Context, e *engine.Engine, worker, id string) (driven int, crash *engine.Crash, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			c, ok := rec.(engine.Crash)
			if !ok {
				panic(rec)
			}
			crash = &c
		}
	}()
	p, err := e.Advance(ctx, worker, id, tickBudget)
	return p.Driven, nil, err
}

// killPoint is where "Kill worker" strikes: the next write lands, then the worker dies before saving the receipt.
const killPoint = string(engine.SentBeforeReceipt)

func (s *server) chaos(w http.ResponseWriter, r *http.Request, sb string, c ledger.Campaign) error {
	var body struct {
		Kind string `json:"kind"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	ctx := r.Context()
	if c.Status != ledger.Running {
		return fail(http.StatusConflict, "campaign already finished")
	}
	var err error
	switch body.Kind {
	case "kill_worker":
		err = s.Ledger.SetChaos(ctx, c.ID, ledger.Chaos{CrashAt: killPoint})
	case "rename_field":
		err = s.Worlds.Update(ctx, sb, func(wd *world.World) error { wd.RenameCIField("conclusion"); return nil })
	case "late_repo":
		err = s.Worlds.Update(ctx, sb, func(wd *world.World) error { wd.AddLateConsumer(s.Now()); return nil })
	default:
		return fail(http.StatusBadRequest, "kind must be kill_worker, rename_field or late_repo")
	}
	if err != nil {
		return err
	}
	if err := s.Ledger.AppendEvent(ctx, c.ID, ledger.Event{At: s.Now(), Worker: "visitor", Text: "chaos: " + body.Kind}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"armed": body.Kind})
	return nil
}

func (s *server) retro(w http.ResponseWriter, r *http.Request, _ string, c ledger.Campaign) error {
	if c.Status == ledger.Running {
		return fail(http.StatusConflict, "the retro is written when the campaign finishes")
	}
	pb, ok := s.Playbooks[c.Playbook]
	if !ok {
		return fmt.Errorf("campaign %s: no playbook %q", c.ID, c.Playbook)
	}
	rt, err := retro.Write(r.Context(), s.Ledger, s.Model, c.ID, pb.Order())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rt)
	return nil
}

// naive runs the retrying-script baseline in a scratch world with the same chaos.
func (s *server) naive(w http.ResponseWriter, r *http.Request, _ string) error {
	var body struct {
		Kill     bool `json:"kill"`
		LateRepo bool `json:"lateRepo"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	now := s.Now()
	scratch := world.NewMemory()
	if err := scratch.Put(r.Context(), "naive", world.Seed(now), now.Add(time.Minute)); err != nil {
		return err
	}
	chaos := naive.Chaos{LateRepo: body.LateRepo}
	if body.Kill {
		chaos.KillAfterWrites = 2 // dies after the first secret update lands, like "Kill worker" on rotate
	}
	res, err := naive.Rotate(r.Context(), world.Env{Store: scratch, Sandbox: "naive", Now: s.Now}, world.RotateTrigger(), chaos)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
