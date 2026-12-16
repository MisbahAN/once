package engine

import (
	"fmt"
	"strconv"
	"strings"
)

// Point is a place where a worker can die between an external write and recording it.
type Point string

// The crash points.
const (
	SentBeforeExecute   Point = "sent_before_execute"
	SentBeforeReceipt   Point = "sent_before_receipt"
	ReceiptBeforeVerify Point = "receipt_before_verify"
)

// Points lists every crash point.
var Points = []Point{SentBeforeExecute, SentBeforeReceipt, ReceiptBeforeVerify}

// Crash is the panic value of an injected crash. Only a worker's top level recovers it.
type Crash struct {
	Point     Point
	Adapter   string
	Operation string
}

func (c Crash) String() string {
	return fmt.Sprintf("crash at %s on %s.%s", c.Point, c.Adapter, c.Operation)
}

// CrashPlan fires once, at the Nth hit of a point (optionally narrowed to an adapter and operation).
type CrashPlan struct {
	Point     Point
	Adapter   string // empty matches any
	Operation string // empty matches any
	N         int
	hits      int
}

// ParseCrashPlan reads "<point>[:<adapter>[:<operation>[:<n>]]]", as in CRASH_AT.
func ParseCrashPlan(s string) (*CrashPlan, error) {
	parts := strings.Split(s, ":")
	if len(parts) > 4 {
		return nil, fmt.Errorf("crash plan %q: too many parts", s)
	}
	p := &CrashPlan{Point: Point(parts[0]), N: 1}
	if !validPoint(p.Point) {
		return nil, fmt.Errorf("crash plan %q: unknown point %q", s, parts[0])
	}
	if len(parts) > 1 {
		p.Adapter = parts[1]
	}
	if len(parts) > 2 {
		p.Operation = parts[2]
	}
	if len(parts) > 3 {
		n, err := strconv.Atoi(parts[3])
		if err != nil || n < 1 {
			return nil, fmt.Errorf("crash plan %q: n must be a positive integer", s)
		}
		p.N = n
	}
	return p, nil
}

func validPoint(p Point) bool {
	for _, v := range Points {
		if v == p {
			return true
		}
	}
	return false
}

// Hit counts a pass through point and reports whether the plan fires now.
func (c *CrashPlan) Hit(point Point, adapter, operation string) bool {
	if c == nil || c.hits >= c.N || point != c.Point ||
		(c.Adapter != "" && c.Adapter != adapter) || (c.Operation != "" && c.Operation != operation) {
		return false
	}
	c.hits++
	return c.hits == c.N
}

// Fired reports whether the plan has already crashed a worker.
func (c *CrashPlan) Fired() bool { return c != nil && c.hits >= c.N }
