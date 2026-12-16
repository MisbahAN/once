package playbook

import (
	"reflect"
	"strings"
	"testing"
)

const valid = `
name: rotate
steps:
  - id: discover
    adapter: github
    operation: find_consumers
    inputs: { value: "${campaign.trigger.accessKeyId}" }
  - id: create
    adapter: iam
    operation: create_key
    dependsOn: [discover]
    inputs: { user: "${campaign.trigger.user}" }
  - id: update
    adapter: github
    operation: update_secret
    dependsOn: [create]
    fanOut: { from: discover.result.repos, as: repo }
    inputs: { repo: "${repo}", value: "${create.result.accessKeyId}", note: "rotated for ${repo}" }
  - id: verify
    adapter: github
    operation: check
    dependsOn: [update]
    onUnknown: { strategy: model_mapping }
`

func TestParseValid(t *testing.T) {
	p, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := p.Order(), []string{"discover", "create", "update", "verify"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if p.Step("update").FanOut.As != "repo" || p.Step("verify").OnUnknown.Strategy != "model_mapping" || p.Step("nope") != nil {
		t.Fatal("steps not indexed")
	}
	if a := p.Ancestors("verify"); !a["discover"] || !a["create"] || !a["update"] || a["verify"] {
		t.Fatalf("ancestors = %v", a)
	}
}

func TestParseRejects(t *testing.T) {
	step := func(extra string) string {
		return "name: p\nsteps:\n  - id: a\n    adapter: x\n    operation: y\n" + extra
	}
	tests := []struct {
		name, yaml, want string
	}{
		{"not yaml", "{", "decode"},
		{"unknown field", step("    retries: 3\n"), "retries"},
		{"no name", "steps: [{id: a, adapter: x, operation: y}]", "missing name"},
		{"no steps", "name: p", "no steps"},
		{"bad id", "name: p\nsteps: [{id: A-1, adapter: x, operation: y}]", "must match"},
		{"reserved id", "name: p\nsteps: [{id: campaign, adapter: x, operation: y}]", "reserved"},
		{"duplicate id", step("  - {id: a, adapter: x, operation: y}\n"), "duplicate"},
		{"no adapter", "name: p\nsteps: [{id: a, operation: y}]", "required"},
		{"unknown dep", step("    dependsOn: [b]\n"), "unknown step"},
		{"cycle", "name: p\nsteps:\n  - {id: a, adapter: x, operation: y, dependsOn: [b]}\n  - {id: b, adapter: x, operation: y, dependsOn: [a]}", "cycle"},
		{"self cycle", step("    dependsOn: [a]\n"), "cycle"},
		{"empty strategy", step("    onUnknown: {strategy: ''}\n"), "strategy"},
		{"ref to non-dependency", step("  - {id: b, adapter: x, operation: y}\n  - {id: c, adapter: x, operation: y, inputs: {v: '${b.result.x}'}}\n"), "not a dependency"},
		{"ref to unknown root", step("    inputs: {v: '${ghost.result}'}\n"), "unknown root"},
		{"ref without result", step("  - {id: b, adapter: x, operation: y, dependsOn: [a], inputs: {v: '${a.inputs}'}}\n"), "result"},
		{"unterminated ref", step("    inputs: {v: '${campaign.x'}\n"), "unterminated"},
		{"bad ref segment", step("    inputs: {v: '${campaign.a b}'}\n"), "bad segment"},
		{"item ref without fan-out", step("    inputs: {v: '${repo}'}\n"), "unknown root"},
		{"fan-out shadows step", step("  - {id: b, adapter: x, operation: y, dependsOn: [a], fanOut: {from: a.result.l, as: a}}\n"), "shadows"},
		{"fan-out from non-dependency", step("  - {id: b, adapter: x, operation: y, fanOut: {from: a.result.l, as: it}}\n"), "not a dependency"},
		{"fan-out from own item", step("  - {id: b, adapter: x, operation: y, fanOut: {from: it.l, as: it}}\n"), "own item"},
		{"read fan-out result", step("  - {id: b, adapter: x, operation: y, dependsOn: [a], fanOut: {from: campaign.l, as: it}}\n  - {id: c, adapter: x, operation: y, dependsOn: [b], inputs: {v: '${b.result.x}'}}\n"), "fan-out step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	roots := map[string]any{
		"campaign": map[string]any{"trigger": map[string]any{"user": "deploy", "n": 2}},
		"discover": map[string]any{"result": map[string]any{"repos": []any{"api", "web"}}},
		"repo":     "api",
	}
	tests := []struct {
		name string
		in   any
		want any
	}{
		{"exact ref keeps type", "${discover.result.repos}", []any{"api", "web"}},
		{"exact ref int", "${campaign.trigger.n}", 2},
		{"embedded interpolates", "user ${campaign.trigger.user} repo ${repo}!", "user deploy repo api!"},
		{"embedded list as json", "repos=${discover.result.repos}", `repos=["api","web"]`},
		{"index", "${discover.result.repos.1}", "web"},
		{"no refs", "plain", "plain"},
		{"nested", map[string]any{"a": []any{"${repo}", 3}}, map[string]any{"a": []any{"api", 3}}},
		{"non-string", 7, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Resolve(tt.in, roots)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
	for _, bad := range []string{"${nope}", "${campaign.missing}", "${discover.result.repos.9}", "${discover.result.repos.x}", "${repo.deeper}", "x ${campaign.trigger", "${bad root}"} {
		if _, err := Resolve(bad, roots); err == nil {
			t.Errorf("Resolve(%q) succeeded", bad)
		}
	}
	if _, err := Resolve([]any{map[string]any{"k": "${nope}"}}, roots); err == nil {
		t.Error("nested error swallowed")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(valid))
	f.Add([]byte("name: p\nsteps: [{id: a, adapter: x, operation: y, dependsOn: [a]}]"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Parse(data)
		if err != nil {
			return
		}
		pos := map[string]int{}
		for i, id := range p.Order() {
			pos[id] = i
		}
		if len(pos) != len(p.Steps) {
			t.Fatalf("order %v misses steps", p.Order())
		}
		for _, s := range p.Steps {
			for _, dep := range s.DependsOn {
				if pos[dep] >= pos[s.ID] {
					t.Fatalf("%s ordered before its dependency %s", s.ID, dep)
				}
			}
		}
	})
}

func FuzzResolve(f *testing.F) {
	for _, s := range []string{"${campaign.a}", "x${campaign.a}y${campaign.b.0}", "${", "}${}", "plain"} {
		f.Add(s)
	}
	roots := map[string]any{"campaign": map[string]any{"a": "A", "b": []any{1, "two"}}}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Resolve(s, roots)
		if err != nil {
			return
		}
		if !strings.Contains(s, "${") && got != s {
			t.Fatalf("string without refs changed: %q -> %#v", s, got)
		}
		if str, ok := got.(string); ok && strings.Contains(s, "${") && strings.Contains(str, "${campaign.") {
			t.Fatalf("ref left unresolved: %q -> %q", s, str)
		}
	})
}
