// Package playbooks embeds the built-in recovery playbooks.
package playbooks

import (
	"embed"
	"fmt"

	"github.com/MisbahAN/once/internal/playbook"
)

//go:embed *.yaml
var files embed.FS

// Names lists the built-in playbooks.
var Names = []string{"rotate", "fix", "notify"}

// Load parses every built-in playbook.
func Load() (map[string]*playbook.Playbook, error) {
	out := map[string]*playbook.Playbook{}
	for _, name := range Names {
		data, err := files.ReadFile(name + ".yaml")
		if err != nil {
			return nil, fmt.Errorf("playbook %s: %w", name, err)
		}
		p, err := playbook.Parse(data)
		if err != nil {
			return nil, err
		}
		out[name] = p
	}
	return out, nil
}
