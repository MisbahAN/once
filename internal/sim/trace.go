package sim

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

// trace is the run's event log; its hash proves two runs of a seed were identical.
type trace struct {
	start time.Time
	lines []string
}

func (t *trace) add(at time.Time, who, format string, args ...any) {
	t.lines = append(t.lines, fmt.Sprintf("%8dms %-6s %s", at.Sub(t.start).Milliseconds(), who, fmt.Sprintf(format, args...)))
}

func (t *trace) hash() uint64 {
	h := fnv.New64a()
	for _, l := range t.lines {
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	return h.Sum64()
}

// tail returns the last n lines.
func (t *trace) tail(n int) string {
	from := max(0, len(t.lines)-n)
	return strings.Join(t.lines[from:], "\n")
}
