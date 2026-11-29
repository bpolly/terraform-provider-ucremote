// Package model holds the provider's pure logic: command validation against
// remote-advertised metadata, and normalisation between Core-API values and
// Terraform state. It performs no I/O and is fully unit tested.
package model

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

// EntityInfo is everything the remote tells us about one entity that is
// relevant to validating a command against it.
type EntityInfo struct {
	EntityID string
	// Exists is false when GET /entities/{id} returned 404.
	Exists bool
	// Available mirrors included_entities[].available (nil when unknown).
	Available *bool
	// EntityCommands is included_entities[].entity_commands (the remote's own
	// list of typed entity commands). nil when no activity/macro includes the
	// entity yet, because /entities/{id} does not publish it.
	EntityCommands []string
	// SimpleCommands is the driver's simple command list.
	SimpleCommands []string
	// Entity is the GET /entities/{id} document (attributes/options), used for
	// selection parameters. May be nil when not fetched.
	Entity *client.Entity
}

// Outcome of validating one command.
type Outcome int

const (
	// Valid means the command was verified against remote metadata.
	Valid Outcome = iota
	// Deferred means it could not be verified at plan time (no metadata yet);
	// Core validates it during apply.
	Deferred
	// Invalid means the remote's metadata rules the command out.
	Invalid
)

// Result of validating one command.
type Result struct {
	Outcome Outcome
	Message string
}

// CommandKey is a stable identity for a command: cmd_id, entity_id and
// sorted params. Commands already live byte-for-byte were accepted by Core,
// so they are not re-validated (some drivers accept values outside their
// advertised lists).
func CommandKey(c client.Command) string {
	keys := make([]string, 0, len(c.Params))
	for k := range c.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []any{c.CmdID, c.EntityID}
	for _, k := range keys {
		parts = append(parts, k, c.Params[k])
	}
	b, _ := json.Marshal(parts)
	return string(b)
}

// ValidateCommand checks a command against the target entity's metadata and
// the global command catalog (GET /cfg/entity/commands).
func ValidateCommand(c client.Command, info *EntityInfo, catalog map[string]client.CommandMetadata) Result {
	if strings.TrimSpace(c.CmdID) == "" {
		return Result{Invalid, "cmd_id must not be empty"}
	}
	if info == nil {
		return Result{Deferred, fmt.Sprintf("no metadata for entity %q; command %s is validated by the remote during apply", c.EntityID, c.CmdID)}
	}
	if !info.Exists {
		return Result{Invalid, fmt.Sprintf("entity %q does not exist on the remote", info.EntityID)}
	}
	if info.Available != nil && !*info.Available {
		return Result{Invalid, fmt.Sprintf("entity %q is unavailable (orphaned: its integration no longer provides it)", info.EntityID)}
	}
	all := append(append([]string{}, info.EntityCommands...), info.SimpleCommands...)
	if info.EntityCommands == nil && !contains(info.SimpleCommands, c.CmdID) {
		// /entities/{id} does not publish typed entity commands; only an
		// activity or macro that includes the entity does. Without that we
		// cannot rule the command out, so Core validates it during apply.
		return Result{Deferred, fmt.Sprintf("entity %q is not included in any activity or macro yet, so its command list is unknown; command %s is validated by the remote during apply", info.EntityID, c.CmdID)}
	}
	if !contains(all, c.CmdID) {
		return Result{Invalid, fmt.Sprintf("command %q is not offered by entity %q (available: %s)", c.CmdID, info.EntityID, summarize(all))}
	}
	if !contains(info.EntityCommands, c.CmdID) {
		// Simple commands take no typed parameters.
		return Result{Valid, ""}
	}
	md, ok := catalog[c.CmdID]
	if !ok {
		return Result{Deferred, fmt.Sprintf("no parameter metadata for %s in /cfg/entity/commands", c.CmdID)}
	}
	var entity *client.Entity
	if info.Entity != nil {
		entity = info.Entity
	}
	if err := ValidateParams(c, md, entity); err != nil {
		return Result{Invalid, err.Error()}
	}
	return Result{Valid, ""}
}

// ValidateParams ports uc-config's validateCommandParameters.
func ValidateParams(c client.Command, md client.CommandMetadata, entity *client.Entity) error {
	defs := map[string]client.CommandParam{}
	for _, p := range md.Params {
		defs[p.Param] = p
	}
	keys := make([]string, 0, len(c.Params))
	for k := range c.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := defs[k]; !ok {
			return fmt.Errorf("unknown parameter %q for %s", k, c.CmdID)
		}
	}
	for _, p := range md.Params {
		v, present := c.Params[p.Param]
		if !present || v == nil {
			if p.Optional == nil || !*p.Optional {
				return fmt.Errorf("missing parameter %q for %s", p.Param, c.CmdID)
			}
			continue
		}
		var valid bool
		switch p.Type {
		case "number":
			f, ok := number(v)
			valid = ok && (p.Min == nil || f >= *p.Min) && (p.Max == nil || f <= *p.Max)
		case "bool":
			_, valid = v.(bool)
		case "enum":
			valid = false
			for _, allowed := range p.Values {
				if jsonEqual(allowed, v) {
					valid = true
					break
				}
			}
		case "regex":
			s, ok := v.(string)
			valid = ok
			if ok && p.Regex != nil {
				// Core uses Rust regex; skip patterns Go's RE2 cannot compile
				// rather than rejecting valid input.
				if re, err := regexp.Compile(*p.Regex); err == nil {
					valid = re.MatchString(s)
				}
			}
		case "selection":
			valid = validSelection(p, v, entity)
		default:
			// Unknown metadata type from a newer firmware: let Core decide.
			continue
		}
		if !valid {
			return fmt.Errorf("invalid value %s for parameter %q of %s", display(v), p.Param, c.CmdID)
		}
	}
	return nil
}

// validSelection enforces a published list (e.g. attributes.source_list).
// Some drivers (Onkyo eISCP) publish no list at all and accept free text such
// as "input-selector tv"; with no list any non-empty string is accepted.
func validSelection(p client.CommandParam, v any, entity *client.Entity) bool {
	var choices []any
	published := false
	if p.Items != nil && entity != nil {
		var src map[string]any
		switch p.Items.Source {
		case "attributes":
			src = entity.Attributes
		case "options":
			src = entity.Options
		}
		if list, ok := src[p.Items.Field].([]any); ok {
			choices, published = list, true
		}
	}
	if published {
		for _, c := range choices {
			if jsonEqual(c, v) {
				return true
			}
		}
		return false
	}
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) != ""
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

func jsonEqual(a, b any) bool {
	fa, aok := number(a)
	fb, bok := number(b)
	if aok && bok {
		return fa == fb
	}
	return reflect.DeepEqual(a, b)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func summarize(list []string) string {
	if len(list) > 12 {
		return strings.Join(list[:12], ", ") + fmt.Sprintf(", … %d more", len(list)-12)
	}
	return strings.Join(list, ", ")
}

func display(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
