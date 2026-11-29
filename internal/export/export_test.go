package export

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

func TestSlugAndNamer(t *testing.T) {
	cases := map[string]string{"Watch Apple TV": "watch_apple_tv", "  Fix: PS5!! ": "fix_ps5", "4K Movie": "n_4k_movie", "": "x", "Ünïcode": "n_code"}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
	n := Namer{}
	if a, b := n.Name("Main"), n.Name("main"); a != "main" || b != "main_2" {
		t.Fatalf("namer: %s %s", a, b)
	}
}

func TestQuoteEscapesTemplates(t *testing.T) {
	if got := Quote(`a ${b} %{c} "d"`); got != `"a $${b} %%{c} \"d\""` {
		t.Fatalf("got %s", got)
	}
}

func parse(t *testing.T, name string, src []byte) {
	t.Helper()
	_, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("%s does not parse: %s\n%s", name, diags.Error(), src)
	}
}

func snapshot(t *testing.T) *Snapshot {
	t.Helper()
	var acts []client.Activity
	var macros []client.Macro
	var ents []client.Entity
	must := func(s string, v any) {
		if err := client.Decode([]byte(s), v); err != nil {
			t.Fatal(err)
		}
	}
	must(`[{"entity_id":"uc.main.act1","name":{"en_US":"Watch TV"},"icon":"uc:tv","description":{"en_US":""},
	  "options":{"ready_check":true,"prevent_sleep":true,
	    "touch_slider":{"enabled":true,"target":{"entity_id":"hass.main.light.room"}},
	    "included_entities":[{"entity_id":"hass.main.light.room","entity_type":"light","name":{"en":"Room"}},
	      {"entity_id":"drv.main.tv","entity_type":"media_player","name":{"en":"TV"}},
	      {"entity_id":"uc.main.mac1","entity_type":"macro","name":{"en":"Start TV"}}],
	    "sequences":{"on":[{"type":"command","command":{"entity_id":"uc.main.mac1","cmd_id":"macro.run","params":{}}},{"type":"delay","delay":250}],"off":[]},
	    "button_mapping":[{"button":"BACK"},{"button":"VOLUME_UP","short_press":{"entity_id":"drv.main.tv","cmd_id":"media_player.volume_up","params":{}}},
	      {"button":"POWER","short_press":{"entity_id":"drv.main.tv","cmd_id":"media_player.toggle"},"long_press":{"entity_id":"drv.main.tv","cmd_id":"media_player.off"}}],
	    "user_interface":{"pages":[{"page_id":"main","name":"New page","grid":{"width":4,"height":6},"items":[
	      {"type":"text","text":"Lights ${x} 50%","location":{"x":0,"y":1},"size":{"width":2,"height":1},
	       "command":{"entity_id":"hass.main.light.room","cmd_id":"light.brightness_percent","params":{"brightness_percent":50}}},
	      {"type":"media_player","media_player_id":"drv.main.tv","location":{"x":0,"y":2},"size":{"width":4,"height":3}}]}]}}}]`, &acts)
	must(`[{"entity_id":"uc.main.mac1","name":{"en":"Start TV"},"icon":"uc:macro",
	  "options":{"included_entities":[{"entity_id":"drv.main.tv","entity_type":"media_player"}],
	  "sequence":[{"type":"command","command":{"entity_id":"drv.main.tv","cmd_id":"media_player.select_source","params":{"source":"input-selector tv"}}}]}}]`, &macros)
	must(`[{"entity_id":"drv.main.tv","entity_type":"media_player","integration_id":"drv.main","name":{"en":"TV"}},
	  {"entity_id":"hass.main.light.room","entity_type":"light","integration_id":"hass.main","name":{"en":"Room"}}]`, &ents)
	return &Snapshot{Activities: acts, Macros: macros, Entities: ents}
}

func TestGenerate(t *testing.T) {
	files, err := Generate(snapshot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"gen_entities.tf", "gen_macros.tf", "gen_activities.tf", "gen_buttons.tf", "gen_pages.tf", "gen_imports.tf"} {
		src, ok := files[f]
		if !ok {
			t.Fatalf("missing %s", f)
		}
		parse(t, f, src)
	}
	imports := string(files["gen_imports.tf"])
	// 1 macro + 1 activity + 2 mapped buttons (BACK is unmapped) + 1 page.
	if n := strings.Count(imports, "import {"); n != 5 {
		t.Fatalf("%d import blocks, want 5:\n%s", n, imports)
	}
	for _, id := range []string{`"uc.main.mac1"`, `"uc.main.act1"`, `"uc.main.act1/VOLUME_UP"`, `"uc.main.act1/POWER"`, `"uc.main.act1/main"`} {
		if !strings.Contains(imports, id) {
			t.Errorf("import %s missing", id)
		}
	}
	acts := string(files["gen_activities.tf"])
	for _, want := range []string{"ucremote_macro.start_tv.id", "local.entities.room_light", "{ delay = 250 }", "prevent_sleep = true", `cmd_id = "macro.run" }`} {
		if !strings.Contains(acts, want) {
			t.Errorf("activities missing %q:\n%s", want, acts)
		}
	}
	if strings.Contains(acts, "params = jsonencode({})") {
		t.Error("empty params rendered")
	}
	pages := string(files["gen_pages.tf"])
	for _, want := range []string{`"Lights $${x} 50%"`, "width = 2", "height = 3", "brightness_percent = 50", "media_player_id = local.entities.tv_media_player"} {
		if !strings.Contains(pages, want) {
			t.Errorf("pages missing %q:\n%s", want, pages)
		}
	}
	macros := string(files["gen_macros.tf"])
	if !strings.Contains(macros, `source = "input-selector tv"`) {
		t.Errorf("macro free-text source lost:\n%s", macros)
	}
	ents := string(files["gen_entities.tf"])
	if !strings.Contains(ents, `room_light = "hass.main.light.room"`) || !strings.Contains(ents, `check "entities_exist"`) {
		t.Errorf("entities file:\n%s", ents)
	}
}

func TestRenderNumbersExactly(t *testing.T) {
	got := Render(map[string]any{"a": json.Number("50"), "b": json.Number("0.25"), "c": true, "d": nil, "e": []any{"x", json.Number("1")}})
	if got != `{ a = 50, b = 0.25, c = true, d = null, e = ["x", 1] }` {
		t.Fatalf("got %s", got)
	}
	if got := Render(map[string]any{"has space": "v", "for": 1}); got != `{ "for" = 1, "has space" = "v" }` {
		t.Fatalf("keys: %s", got)
	}
}

func TestNamerNeverRepeats(t *testing.T) {
	n := Namer{}
	seen := map[string]bool{}
	for _, s := range []string{"TV", "TV", "TV 2", "tv_2", "TV"} {
		got := n.Name(s)
		if seen[got] {
			t.Fatalf("Name(%q) = %q, already handed out", s, got)
		}
		seen[got] = true
	}
}

// Hostile or awkward names from the remote must still produce unique,
// parseable configuration.
func TestGenerateAwkwardNames(t *testing.T) {
	var s Snapshot
	must := func(src string, v any) {
		if err := client.Decode([]byte(src), v); err != nil {
			t.Fatal(err)
		}
	}
	must(`[{"entity_id":"a1","name":{"en":"TV"},"options":{
	    "button_mapping":[{"button":"X\n}\nresource \"null_resource\" \"pwn\" {\n","short_press":{"entity_id":"e","cmd_id":"c"}}],
	    "user_interface":{"pages":[{"page_id":"p1","name":"Main Remote","grid":{"width":4,"height":6}}]}}},
	  {"entity_id":"a2","name":{"en":"TV Main"},"options":{
	    "user_interface":{"pages":[{"page_id":"p2","name":"Remote","grid":{"width":4,"height":6}}]}}}]`, &s.Activities)
	must(`[{"entity_id":"m1","name":{"en":"4K Movie"},"options":{}},{"entity_id":"m2","name":{"en":"TV"},"options":{}},
	  {"entity_id":"m3","name":{"en":"TV"},"options":{}},{"entity_id":"m4","name":{"en":"TV 2"},"options":{}}]`, &s.Macros)
	files, err := Generate(&s)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range files {
		parse(t, name, src)
	}
	for name, src := range files {
		if strings.Contains(string(src), `resource "null_resource"`) {
			t.Fatalf("button name injected a block into %s:\n%s", name, src)
		}
	}
	imports := string(files["gen_imports.tf"])
	tos := map[string]bool{}
	for _, line := range strings.Split(imports, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "to ") {
			continue
		}
		if tos[line] {
			t.Errorf("duplicate import target %q:\n%s", line, imports)
		}
		tos[line] = true
	}
	if !strings.Contains(imports, "ucremote_macro.n_4k_movie") {
		t.Errorf("digit-leading macro not guarded:\n%s", imports)
	}
}
