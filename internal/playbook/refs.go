package playbook

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type ref struct {
	root string
	path []string
}

var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func parseRef(raw string) (ref, error) {
	parts := strings.Split(raw, ".")
	if !idPattern.MatchString(parts[0]) {
		return ref{}, fmt.Errorf("ref %q: bad root", raw)
	}
	for _, seg := range parts[1:] {
		if !segmentPattern.MatchString(seg) {
			return ref{}, fmt.Errorf("ref %q: bad segment %q", raw, seg)
		}
	}
	return ref{root: parts[0], path: parts[1:]}, nil
}

// findRefs returns the refs inside each ${...} of s.
func findRefs(s string) ([]string, error) {
	var refs []string
	for {
		start := strings.Index(s, "${")
		if start < 0 {
			return refs, nil
		}
		end := strings.IndexByte(s[start:], '}')
		if end < 0 {
			return nil, fmt.Errorf("unterminated ref in %q", s)
		}
		refs = append(refs, s[start+2:start+end])
		s = s[start+end+1:]
	}
}

// Resolve replaces refs in v using roots ("campaign", step IDs, the fan-out item).
// A string that is exactly one ref takes the referenced value with its type;
// refs embedded in longer strings are interpolated as text.
func Resolve(v any, roots map[string]any) (any, error) {
	switch v := v.(type) {
	case string:
		return resolveString(v, roots)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			r, err := Resolve(e, roots)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			r, err := Resolve(e, roots)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

// Lookup returns the value a bare ref (no ${}) points at.
func Lookup(raw string, roots map[string]any) (any, error) {
	r, err := parseRef(raw)
	if err != nil {
		return nil, err
	}
	cur, ok := roots[r.root]
	if !ok {
		return nil, fmt.Errorf("ref %q: %s has no value yet", raw, r.root)
	}
	for _, seg := range r.path {
		switch c := cur.(type) {
		case map[string]any:
			if cur, ok = c[seg]; !ok {
				return nil, fmt.Errorf("ref %q: no field %q", raw, seg)
			}
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(c) {
				return nil, fmt.Errorf("ref %q: bad index %q", raw, seg)
			}
			cur = c[i]
		default:
			return nil, fmt.Errorf("ref %q: cannot read %q of a %T", raw, seg, cur)
		}
	}
	return cur, nil
}

func resolveString(s string, roots map[string]any) (any, error) {
	if strings.HasPrefix(s, "${") && strings.IndexByte(s, '}') == len(s)-1 {
		return Lookup(s[2:len(s)-1], roots)
	}
	var b strings.Builder
	for {
		start := strings.Index(s, "${")
		if start < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		end := strings.IndexByte(s[start:], '}')
		if end < 0 {
			return nil, errors.New("unterminated ref")
		}
		val, err := Lookup(s[start+2:start+end], roots)
		if err != nil {
			return nil, err
		}
		text, err := asText(val)
		if err != nil {
			return nil, err
		}
		b.WriteString(s[:start])
		b.WriteString(text)
		s = s[start+end+1:]
	}
}

func asText(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case int, int64, float64, bool:
		return fmt.Sprint(v), nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("interpolate %T: %w", v, err)
	}
	return string(b), nil
}
