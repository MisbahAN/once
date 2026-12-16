// Package playbook loads recovery playbooks: YAML DAGs of steps, each run by an adapter.
package playbook

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

// Playbook is a validated DAG of steps.
type Playbook struct {
	Name  string `yaml:"name"`
	Steps []Step `yaml:"steps"`

	idToStep map[string]*Step
	order    []string
}

// Step is one node: an adapter operation, run once per fan-out item.
type Step struct {
	ID        string         `yaml:"id"`
	Adapter   string         `yaml:"adapter"`
	Operation string         `yaml:"operation"`
	DependsOn []string       `yaml:"dependsOn"`
	Inputs    map[string]any `yaml:"inputs"`
	FanOut    *FanOut        `yaml:"fanOut"`
	OnUnknown *OnUnknown     `yaml:"onUnknown"`
}

// FanOut creates one action per item of the list at From, passing the item as input As.
type FanOut struct {
	From string `yaml:"from"`
	As   string `yaml:"as"`
}

// OnUnknown names the strategy that may propose verify overrides when verify cannot tell.
type OnUnknown struct {
	Strategy string `yaml:"strategy"`
}

var idPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]{0,63}$`)

// Parse decodes and validates a playbook. Unknown fields are errors, so typos fail at load.
func Parse(data []byte) (*Playbook, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var p Playbook
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("decode playbook: %w", err)
	}
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("playbook %q: %w", p.Name, err)
	}
	return &p, nil
}

// Step returns the step with id, or nil.
func (p *Playbook) Step(id string) *Step { return p.idToStep[id] }

// Order returns step IDs so that every step comes after its dependencies.
func (p *Playbook) Order() []string { return slices.Clone(p.order) }

func (p *Playbook) validate() error {
	if p.Name == "" {
		return errors.New("missing name")
	}
	if len(p.Steps) == 0 {
		return errors.New("no steps")
	}
	p.idToStep = make(map[string]*Step, len(p.Steps))
	for i := range p.Steps {
		s := &p.Steps[i]
		if !idPattern.MatchString(s.ID) {
			return fmt.Errorf("step %d: id %q must match %s", i, s.ID, idPattern)
		}
		if s.ID == "campaign" {
			return errors.New(`step id "campaign" is reserved`)
		}
		if _, dup := p.idToStep[s.ID]; dup {
			return fmt.Errorf("duplicate step id %q", s.ID)
		}
		if s.Adapter == "" || s.Operation == "" {
			return fmt.Errorf("step %s: adapter and operation are required", s.ID)
		}
		if s.OnUnknown != nil && s.OnUnknown.Strategy == "" {
			return fmt.Errorf("step %s: onUnknown needs a strategy", s.ID)
		}
		p.idToStep[s.ID] = s
	}
	for _, s := range p.Steps {
		for _, dep := range s.DependsOn {
			if _, ok := p.idToStep[dep]; !ok {
				return fmt.Errorf("step %s depends on unknown step %q", s.ID, dep)
			}
		}
	}
	order, err := p.topoOrder()
	if err != nil {
		return err
	}
	p.order = order
	for _, s := range p.Steps {
		if err := p.checkRefs(&s); err != nil {
			return fmt.Errorf("step %s: %w", s.ID, err)
		}
	}
	return nil
}

// topoOrder is Kahn's algorithm, taking ready steps in declaration order so the result is stable.
func (p *Playbook) topoOrder() ([]string, error) {
	done := make(map[string]bool, len(p.Steps))
	order := make([]string, 0, len(p.Steps))
	for len(order) < len(p.Steps) {
		progressed := false
		for _, s := range p.Steps {
			if done[s.ID] || !allIn(s.DependsOn, done) {
				continue
			}
			done[s.ID] = true
			order = append(order, s.ID)
			progressed = true
		}
		if !progressed {
			return nil, errors.New("dependency cycle")
		}
	}
	return order, nil
}

func allIn(ids []string, set map[string]bool) bool {
	for _, id := range ids {
		if !set[id] {
			return false
		}
	}
	return true
}

// Ancestors returns every step id transitively depended on by id.
func (p *Playbook) Ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		for _, dep := range p.idToStep[id].DependsOn {
			if !seen[dep] {
				seen[dep] = true
				walk(dep)
			}
		}
	}
	walk(id)
	return seen
}

// checkRefs enforces that a step only reads the campaign, its own fan-out item, or steps it transitively depends on.
func (p *Playbook) checkRefs(s *Step) error {
	ancestors := p.Ancestors(s.ID)
	check := func(raw string) error {
		r, err := parseRef(raw)
		if err != nil {
			return err
		}
		switch {
		case r.root == "campaign":
			return nil
		case s.FanOut != nil && r.root == s.FanOut.As:
			return nil
		case p.idToStep[r.root] == nil:
			return fmt.Errorf("ref %q: unknown root %q", raw, r.root)
		case !ancestors[r.root]:
			return fmt.Errorf("ref %q: %s is not a dependency", raw, r.root)
		case p.idToStep[r.root].FanOut != nil:
			return fmt.Errorf("ref %q: cannot read a fan-out step's result", raw)
		case len(r.path) == 0 || r.path[0] != "result":
			return fmt.Errorf("ref %q: step refs must read <step>.result", raw)
		}
		return nil
	}
	if s.FanOut != nil {
		if !idPattern.MatchString(s.FanOut.As) {
			return fmt.Errorf("fanOut.as %q must match %s", s.FanOut.As, idPattern)
		}
		if s.FanOut.As == "campaign" || p.idToStep[s.FanOut.As] != nil {
			return fmt.Errorf("fanOut.as %q shadows a step or the campaign", s.FanOut.As)
		}
		r, err := parseRef(s.FanOut.From)
		if err != nil {
			return fmt.Errorf("fanOut.from: %w", err)
		}
		if r.root == s.FanOut.As {
			return errors.New("fanOut.from cannot read its own item")
		}
		if err := check(s.FanOut.From); err != nil {
			return fmt.Errorf("fanOut.from: %w", err)
		}
	}
	return walkStrings(s.Inputs, func(str string) error {
		refs, err := findRefs(str)
		if err != nil {
			return err
		}
		for _, raw := range refs {
			if err := check(raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func walkStrings(v any, fn func(string) error) error {
	switch v := v.(type) {
	case string:
		return fn(v)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if err := walkStrings(v[k], fn); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range v {
			if err := walkStrings(e, fn); err != nil {
				return err
			}
		}
	}
	return nil
}
