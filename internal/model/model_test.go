package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

func ptr[T any](v T) *T { return &v }

func num(s string) json.Number { return json.Number(s) }

var catalog = map[string]client.CommandMetadata{
	"media_player.select_source": {ID: "media_player.select_source", Params: []client.CommandParam{
		{Param: "source", Type: "selection", Items: &struct {
			Source string `json:"source"`
			Field  string `json:"field"`
		}{Source: "attributes", Field: "source_list"}},
	}},
	"light.brightness_percent": {ID: "light.brightness_percent", Params: []client.CommandParam{
		{Param: "brightness_percent", Type: "number", Min: ptr(0.0), Max: ptr(100.0)},
	}},
	"remote.send": {ID: "remote.send", Params: []client.CommandParam{
		{Param: "command", Type: "regex", Regex: ptr(`^[A-Z_]{1,10}$`)},
		{Param: "repeat", Type: "number", Optional: ptr(true), Min: ptr(0.0), Max: ptr(20.0)},
	}},
	"media_player.on": {ID: "media_player.on"},
	"x.enum":          {ID: "x.enum", Params: []client.CommandParam{{Param: "mode", Type: "enum", Values: []any{"A", "B"}}}},
	"x.bool":          {ID: "x.bool", Params: []client.CommandParam{{Param: "flag", Type: "bool"}}},
}

func player(withList bool) *EntityInfo {
	e := &client.Entity{EntityID: "mp", Attributes: map[string]any{}}
	if withList {
		e.Attributes["source_list"] = []any{"HDMI 1", "HDMI 2"}
	}
	return &EntityInfo{
		EntityID: "mp", Exists: true, Entity: e,
		EntityCommands: []string{"media_player.on", "media_player.select_source"},
		SimpleCommands: []string{"INPUT_GAME"},
	}
}

func TestValidateCommand(t *testing.T) {
	cases := []struct {
		name string
		cmd  client.Command
		info *EntityInfo
		want Outcome
		msg  string
	}{
		{"typed ok", client.Command{EntityID: "mp", CmdID: "media_player.on"}, player(true), Valid, ""},
		{"simple ok", client.Command{EntityID: "mp", CmdID: "INPUT_GAME"}, player(true), Valid, ""},
		{"unknown command", client.Command{EntityID: "mp", CmdID: "media_player.bogus"}, player(true), Invalid, "not offered"},
		{"source in list", client.Command{EntityID: "mp", CmdID: "media_player.select_source", Params: map[string]any{"source": "HDMI 2"}}, player(true), Valid, ""},
		{"source not in list", client.Command{EntityID: "mp", CmdID: "media_player.select_source", Params: map[string]any{"source": "HDMI 9"}}, player(true), Invalid, "invalid value"},
		// Onkyo: no source_list published -> any non-empty string is accepted.
		{"free-text source, no list", client.Command{EntityID: "mp", CmdID: "media_player.select_source", Params: map[string]any{"source": "input-selector tv"}}, player(false), Valid, ""},
		{"empty source, no list", client.Command{EntityID: "mp", CmdID: "media_player.select_source", Params: map[string]any{"source": "  "}}, player(false), Invalid, "invalid value"},
		{"missing entity", client.Command{EntityID: "gone", CmdID: "media_player.on"}, &EntityInfo{EntityID: "gone"}, Invalid, "does not exist"},
		{"unavailable entity", client.Command{EntityID: "mp", CmdID: "media_player.on"}, func() *EntityInfo { i := player(true); i.Available = ptr(false); return i }(), Invalid, "unavailable"},
		// Entity not included anywhere yet: entity_commands unknown -> defer to apply.
		{"no metadata yet", client.Command{EntityID: "mp", CmdID: "media_player.on"}, &EntityInfo{EntityID: "mp", Exists: true, SimpleCommands: []string{"X"}}, Deferred, "validated by the remote during apply"},
		{"nil info", client.Command{EntityID: "mp", CmdID: "media_player.on"}, nil, Deferred, ""},
		{"empty cmd", client.Command{EntityID: "mp"}, player(true), Invalid, "cmd_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateCommand(tc.cmd, tc.info, catalog)
			if got.Outcome != tc.want {
				t.Fatalf("outcome = %v (%s), want %v", got.Outcome, got.Message, tc.want)
			}
			if tc.msg != "" && !strings.Contains(got.Message, tc.msg) {
				t.Fatalf("message %q does not contain %q", got.Message, tc.msg)
			}
		})
	}
}

func TestValidateParams(t *testing.T) {
	info := &EntityInfo{EntityID: "e", Exists: true, EntityCommands: []string{"light.brightness_percent", "remote.send", "x.enum", "x.bool"}}
	cases := []struct {
		cmd  client.Command
		ok   bool
		want string
	}{
		{client.Command{CmdID: "light.brightness_percent", Params: map[string]any{"brightness_percent": num("50")}}, true, ""},
		{client.Command{CmdID: "light.brightness_percent", Params: map[string]any{"brightness_percent": num("101")}}, false, "invalid value"},
		{client.Command{CmdID: "light.brightness_percent", Params: map[string]any{"brightness_percent": "50"}}, false, "invalid value"},
		{client.Command{CmdID: "light.brightness_percent"}, false, "missing parameter"},
		{client.Command{CmdID: "light.brightness_percent", Params: map[string]any{"brightness_percent": num("5"), "x": 1}}, false, "unknown parameter"},
		{client.Command{CmdID: "remote.send", Params: map[string]any{"command": "POWER"}}, true, ""},
		{client.Command{CmdID: "remote.send", Params: map[string]any{"command": "power"}}, false, "invalid value"},
		{client.Command{CmdID: "x.enum", Params: map[string]any{"mode": "B"}}, true, ""},
		{client.Command{CmdID: "x.enum", Params: map[string]any{"mode": "C"}}, false, "invalid value"},
		{client.Command{CmdID: "x.bool", Params: map[string]any{"flag": true}}, true, ""},
		{client.Command{CmdID: "x.bool", Params: map[string]any{"flag": "true"}}, false, "invalid value"},
	}
	for _, tc := range cases {
		tc.cmd.EntityID = "e"
		got := ValidateCommand(tc.cmd, info, catalog)
		if (got.Outcome == Valid) != tc.ok || (!tc.ok && !strings.Contains(got.Message, tc.want)) {
			t.Errorf("%s %v: got %v %q", tc.cmd.CmdID, tc.cmd.Params, got.Outcome, got.Message)
		}
	}
}

func TestCommandKeyOrderIndependent(t *testing.T) {
	a := client.Command{EntityID: "e", CmdID: "c", Params: map[string]any{"a": 1, "b": "x"}}
	b := client.Command{EntityID: "e", CmdID: "c", Params: map[string]any{"b": "x", "a": 1}}
	if CommandKey(a) != CommandKey(b) {
		t.Fatal("command keys differ by param order")
	}
	if CommandKey(a) == CommandKey(client.Command{EntityID: "e", CmdID: "c"}) {
		t.Fatal("params ignored in command key")
	}
}

func TestParamsJSONRoundTripKeepsIntegers(t *testing.T) {
	var live map[string]any
	if err := client.Decode([]byte(`{"brightness_percent":50,"source":"HDMI 1","ratio":0.5}`), &live); err != nil {
		t.Fatal(err)
	}
	s, err := ParamsToJSON(live)
	if err != nil {
		t.Fatal(err)
	}
	if s != `{"brightness_percent":50,"ratio":0.5,"source":"HDMI 1"}` {
		t.Fatalf("got %s", s)
	}
	back, err := ParamsFromJSON(s)
	if err != nil || !reflect.DeepEqual(back, live) {
		t.Fatalf("round trip: %v %v", back, err)
	}
	if _, err := ParamsFromJSON(`[1]`); err == nil {
		t.Fatal("array accepted as params")
	}
	if _, err := ParamsFromJSON(`null`); err == nil {
		t.Fatal("null accepted as params")
	}
}

func TestKeepEmptyParams(t *testing.T) {
	// Core returns params: {} for parameterless commands; state keeps null.
	if s, ok, _ := KeepEmptyParams(map[string]any{}, nil); ok || s != "" {
		t.Fatalf("empty params -> %q %v, want null", s, ok)
	}
	// An explicit "{}" in config stays "{}" (no perpetual diff).
	empty := "{}"
	if s, ok, _ := KeepEmptyParams(map[string]any{}, &empty); !ok || s != "{}" {
		t.Fatalf("explicit {} -> %q %v", s, ok)
	}
	if s, ok, _ := KeepEmptyParams(map[string]any{"a": num("1")}, nil); !ok || s != `{"a":1}` {
		t.Fatalf("params -> %q %v", s, ok)
	}
}

func TestSetEqualIgnoresOrder(t *testing.T) {
	// Core canonicalises membership into entity-ID order.
	if !SetEqual([]string{"light.b", "hass.a", "uc.c"}, []string{"hass.a", "light.b", "uc.c"}) {
		t.Fatal("reordered membership reported as different")
	}
	if SetEqual([]string{"a", "b"}, []string{"a", "c"}) || SetEqual([]string{"a"}, []string{"a", "a"}) {
		t.Fatal("different sets reported equal")
	}
}

func step(cmd, entity string, params map[string]any) client.Step {
	return client.Step{Type: "command", Command: &client.Command{EntityID: entity, CmdID: cmd, Params: params}}
}

func delay(ms int64) client.Step { return client.Step{Type: "delay", Delay: &ms} }

func TestSequenceDiffExact(t *testing.T) {
	base := []client.Step{step("media_player.on", "tv", nil), delay(500), step("media_player.select_source", "avr", map[string]any{"source": "bd"})}
	same := []client.Step{step("media_player.on", "tv", map[string]any{}), delay(500), step("media_player.select_source", "avr", map[string]any{"source": "bd"})}
	if i := SequenceDiff(base, same); i != -1 {
		t.Fatalf("identical sequences differ at %d", i)
	}
	// Regression for uc-config 0.3.2: reordering a delay and a command must be a
	// difference at the first swapped index, never projected away.
	swapped := []client.Step{delay(500), step("media_player.on", "tv", nil), base[2]}
	if i := SequenceDiff(base, swapped); i != 0 {
		t.Fatalf("swapped steps: diff at %d, want 0", i)
	}
	changedParam := []client.Step{base[0], base[1], step("media_player.select_source", "avr", map[string]any{"source": "game"})}
	if i := SequenceDiff(base, changedParam); i != 2 {
		t.Fatalf("param change: diff at %d, want 2", i)
	}
	if i := SequenceDiff(base, base[:2]); i != 2 {
		t.Fatalf("removed step: diff at %d, want 2", i)
	}
	if i := SequenceDiff(base, []client.Step{base[0], delay(501), base[2]}); i != 1 {
		t.Fatalf("delay change: diff at %d, want 1", i)
	}
}

func TestBuildPatchStripsReadOnlyAndPreservesUnmodelled(t *testing.T) {
	live := map[string]any{
		"entity_id": "uc.main.x",
		"name":      map[string]any{"en": "Old"},
		"options": map[string]any{
			"included_entities": []any{map[string]any{"entity_id": "a"}},
			"editable":          true,
			"activity_group":    map[string]any{"group_id": "g"},
			"button_mapping":    []any{},
			"user_interface":    map[string]any{"pages": []any{}},
			"error_policy":      "continue_transition",
			"ready_check":       true,
			"sequences":         map[string]any{"on": []any{}},
		},
	}
	got := BuildPatch(live, map[string]any{"name": map[string]string{"en": "New"}, "icon": nil},
		map[string]any{"entity_ids": []string{"a", "b"}, "sequences": map[string]any{"on": []client.Step{delay(1)}}})
	opts := got["options"].(map[string]any)
	for _, k := range ReadOnlyOptions() {
		if _, ok := opts[k]; ok {
			t.Errorf("read-only option %s not stripped", k)
		}
	}
	if opts["error_policy"] != "continue_transition" || opts["ready_check"] != true {
		t.Errorf("unmodelled options not preserved: %v", opts)
	}
	if !reflect.DeepEqual(opts["entity_ids"], []string{"a", "b"}) {
		t.Errorf("entity_ids not kept: %v", opts["entity_ids"])
	}
	if _, ok := got["entity_id"]; ok {
		t.Error("non-writable top-level field copied")
	}
	if _, ok := got["icon"]; ok {
		t.Error("nil desired value written")
	}
	if _, ok := live["options"].(map[string]any)["entity_ids"]; ok {
		t.Error("live document mutated")
	}
}

func TestIsDefaultSize(t *testing.T) {
	one, two := int64(1), int64(2)
	if !IsDefaultSize(nil) || !IsDefaultSize(&client.ItemSize{Width: &one}) || IsDefaultSize(&client.ItemSize{Height: &two}) {
		t.Fatal("IsDefaultSize wrong")
	}
}
