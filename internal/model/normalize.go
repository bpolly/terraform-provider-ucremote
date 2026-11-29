package model

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

// ParamsToJSON renders command params as compact JSON with sorted keys, or
// "" when there are none. Numbers are json.Number, so 50 stays 50.
func ParamsToJSON(p map[string]any) (string, error) {
	if len(p) == 0 {
		return "", nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode params: %w", err)
	}
	return string(b), nil
}

// ParamsFromJSON parses a params JSON object ("" means none).
func ParamsFromJSON(s string) (map[string]any, error) {
	if s == "" {
		return nil, nil
	}
	var m map[string]any
	if err := client.Decode([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("params must be a JSON object: %w", err)
	}
	if m == nil {
		return nil, fmt.Errorf("params must be a JSON object, not null")
	}
	return m, nil
}

// KeepEmptyParams decides how live params map onto state: Core returns
// `params: {}` for commands without parameters. That is the same as no
// params, so state holds null unless the prior value was explicitly "{}".
func KeepEmptyParams(live map[string]any, prior *string) (string, bool, error) {
	if len(live) == 0 {
		if prior != nil && *prior == "{}" {
			return "{}", true, nil
		}
		return "", false, nil
	}
	s, err := ParamsToJSON(live)
	return s, true, err
}

// IsDefaultSize reports whether an item size is Core's 1x1 default.
func IsDefaultSize(s *client.ItemSize) bool {
	if s == nil {
		return true
	}
	w, h := int64(1), int64(1)
	if s.Width != nil {
		w = *s.Width
	}
	if s.Height != nil {
		h = *s.Height
	}
	return w == 1 && h == 1
}

// SetEqual compares two ID lists as sets. Core canonicalises activity
// membership (it reorders entity_ids), so order never matters.
func SetEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string{}, a...)
	y := append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// SequenceDiff compares two sequences exactly, index by index, and returns
// the first differing index (or -1). Unlike uc-config 0.3.2's projection it
// never drops fields when step shapes differ, so a delay step replaced by a
// command step (or reordered steps) is always a difference.
func SequenceDiff(a, b []client.Step) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if i >= len(a) || i >= len(b) || !StepEqual(a[i], b[i]) {
			return i
		}
	}
	return -1
}

// StepEqual compares two steps exactly (params compared as JSON values).
func StepEqual(a, b client.Step) bool {
	if a.Type != b.Type {
		return false
	}
	if (a.Delay == nil) != (b.Delay == nil) || (a.Delay != nil && *a.Delay != *b.Delay) {
		return false
	}
	if (a.Command == nil) != (b.Command == nil) {
		return false
	}
	if a.Command == nil {
		return true
	}
	return CommandEqual(*a.Command, *b.Command)
}

// CommandEqual compares commands exactly; nil and empty params are equal.
func CommandEqual(a, b client.Command) bool {
	if a.CmdID != b.CmdID || a.EntityID != b.EntityID {
		return false
	}
	pa, _ := ParamsToJSON(a.Params)
	pb, _ := ParamsToJSON(b.Params)
	return canonicalJSON(pa) == canonicalJSON(pb)
}

func canonicalJSON(s string) string {
	if s == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Commands returns every command in a sequence.
func Commands(steps []client.Step) []client.Command {
	var out []client.Command
	for _, s := range steps {
		if s.Command != nil {
			out = append(out, *s.Command)
		}
	}
	return out
}
