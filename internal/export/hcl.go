// Package export renders live remote configuration as Terraform HCL with
// import blocks, so an existing remote can be adopted with zero changes.
package export

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// Expr is a raw HCL expression (rendered verbatim).
type Expr string

// Attr is one ordered object attribute.
type Attr struct {
	Key   string
	Value any
}

// Obj is an ordered HCL object.
type Obj []Attr

// Quote renders s as an HCL string literal, escaping `${` and `%{`.
func Quote(s string) string {
	return strings.TrimSpace(string(hclwrite.TokensForValue(cty.StringVal(s)).Bytes()))
}

// Render renders a Go value as an HCL expression.
func Render(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case Expr:
		return string(x)
	case string:
		return Quote(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return fmt.Sprint(x)
	case int64:
		return fmt.Sprint(x)
	case float64:
		return fmt.Sprint(x)
	case json.Number:
		return x.String()
	case Obj:
		if len(x) == 0 {
			return "{}"
		}
		parts := make([]string, 0, len(x))
		for _, a := range x {
			parts = append(parts, fmt.Sprintf("%s = %s", key(a.Key), Render(a.Value)))
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		o := Obj{}
		for _, k := range keys {
			o = append(o, Attr{k, x[k]})
		}
		return Render(o)
	case map[string]string:
		m := map[string]any{}
		for k, s := range x {
			m[k] = s
		}
		return Render(m)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, Render(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, Quote(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []Expr:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, string(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	panic(fmt.Sprintf("export: cannot render %T", v))
}

// key renders an object key: bare identifier when possible, else quoted.
func key(k string) string {
	if isIdent(k) {
		return k
	}
	return Quote(k)
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
		case i > 0 && (r == '-' || (r >= '0' && r <= '9')):
		default:
			return false
		}
	}
	// Reserved words that are not valid bare keys in all positions.
	switch s {
	case "true", "false", "null", "for", "in", "if":
		return false
	}
	return true
}

// Slug turns a display name into a Terraform identifier.
func Slug(s string) string {
	var b strings.Builder
	prevUnderscore := true
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "x"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "n_" + out
	}
	return out
}

// Namer hands out unique identifiers.
type Namer map[string]bool

// Name returns a slug for s that this Namer has not returned before. A
// suffixed candidate is checked too, so "TV", "TV", "TV 2" cannot collide.
func (n Namer) Name(s string) string {
	base := Slug(s)
	cand := base
	for i := 2; n[cand]; i++ {
		cand = fmt.Sprintf("%s_%d", base, i)
	}
	n[cand] = true
	return cand
}

// Format runs hclwrite's formatter.
func Format(src string) []byte { return hclwrite.Format([]byte(src)) }
