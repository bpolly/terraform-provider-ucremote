package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

// Acceptance tests run ONLY against the UC Core Simulator
// (docker image unfoldedcircle/core-simulator). They refuse to run unless
// GET /pub/version reports a simulator, so they can never touch a real
// remote even if UC_HOST is set in the environment.
//
//	make sim-up && make testacc
//
// Env: UCREMOTE_ACC_HOST (default http://localhost:18080),
// UCREMOTE_ACC_API_KEY (optional; created via the simulator's default
// web-configurator account when empty).

var (
	accOnce sync.Once
	accHost string
	accKey  string
	accErr  error
	accTV   string // IR remote entity used by tests
	accAVR  string // second IR remote entity
)

func protoV6Factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"ucremote": providerserver.NewProtocol6WithError(New("test")()),
	}
}

func simRequest(method, path, user, pass, key string, body any, out any) error {
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(accHost, "/")+"/api"+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		req.SetBasicAuth(user, pass)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode > 299 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func accSetup(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 to run acceptance tests against the UC Core Simulator")
	}
	accOnce.Do(func() {
		accHost = os.Getenv("UCREMOTE_ACC_HOST")
		if accHost == "" {
			accHost = "http://localhost:18080"
		}
		var v client.Version
		if accErr = simRequest("GET", "/pub/version", "", "", "", nil, &v); accErr != nil {
			accErr = fmt.Errorf("simulator not reachable at %s (run `make sim-up`): %w", accHost, accErr)
			return
		}
		if !strings.Contains(v.DeviceName, "Simulator") {
			accErr = fmt.Errorf("refusing to run acceptance tests: %s reports device_name %q, not the UC Core Simulator", accHost, v.DeviceName)
			return
		}
		accKey = os.Getenv("UCREMOTE_ACC_API_KEY")
		if accKey == "" {
			var k struct {
				APIKey string `json:"api_key"`
			}
			name := fmt.Sprintf("tf-acc-%d", time.Now().UnixNano())
			if accErr = simRequest("POST", "/auth/api_keys", "web-configurator", "1234", "", map[string]any{"name": name, "scopes": []string{"admin"}}, &k); accErr != nil {
				return
			}
			accKey = k.APIKey
		}
		accTV, accErr = ensureRemote("Acc TV")
		if accErr == nil {
			accAVR, accErr = ensureRemote("Acc AVR")
		}
	})
	if accErr != nil {
		t.Fatal(accErr)
	}
	// Make sure the provider under test never picks up a real remote.
	t.Setenv("UC_HOST", accHost)
	t.Setenv("UC_API_KEY", accKey)
	t.Setenv("UC_READ_ONLY", "")
}

// ensureRemote finds or creates an IR remote entity on the simulator.
func ensureRemote(name string) (string, error) {
	var list []client.Entity
	if err := simRequest("GET", "/entities?entity_types=remote&limit=100", "", "", accKey, nil, &list); err != nil {
		return "", err
	}
	for _, e := range list {
		if e.Name["en"] == name {
			return e.EntityID, nil
		}
	}
	var created client.Entity
	err := simRequest("POST", "/remotes", "", "", accKey, map[string]any{
		"name": map[string]string{"en": name}, "custom_codeset": map[string]string{"device_name": name, "device_type": "television"},
	}, &created)
	return created.EntityID, err
}

func providerBlock() string {
	return fmt.Sprintf("provider \"ucremote\" {\n  host = %q\n  api_key = %q\n}\n", accHost, accKey)
}

func send(entity, command string, repeat int) string {
	return fmt.Sprintf(`{ entity_id = %q, cmd_id = "remote.send", params = jsonencode({ command = %q, repeat = %d }) }`, entity, command, repeat)
}

func fullConfig(name string, entityOrder []string, onSwap bool, mapLong bool, pageText string) string {
	members := make([]string, 0, len(entityOrder))
	for _, e := range entityOrder {
		if e == "macro" {
			members = append(members, "ucremote_macro.m.id")
		} else {
			members = append(members, fmt.Sprintf("%q", e))
		}
	}
	on := fmt.Sprintf(`[
    { command = { entity_id = ucremote_macro.m.id, cmd_id = "macro.run" } },
    { delay = 750 },
    { command = %s },
  ]`, send(accTV, "INPUT_HDMI1", 1))
	if onSwap {
		on = fmt.Sprintf(`[
    { delay = 750 },
    { command = { entity_id = ucremote_macro.m.id, cmd_id = "macro.run" } },
    { command = %s },
  ]`, send(accTV, "INPUT_HDMI1", 1))
	}
	long := ""
	if mapLong {
		long = "long_press = " + send(accTV, "VOL_UP", 5)
	}
	return providerBlock() + fmt.Sprintf(`
resource "ucremote_macro" "m" {
  name       = { en = "%[1]s macro" }
  icon       = "uc:macro"
  entity_ids = [%[2]q]
  sequence = [
    { command = %[3]s },
    { delay = 300 },
    { command = %[4]s },
  ]
}

resource "ucremote_activity" "a" {
  name         = { en = %[1]q }
  entity_ids   = [%[5]s]
  ready_check  = true
  on_sequence  = %[6]s
  off_sequence = [{ command = %[7]s }]
}

resource "ucremote_activity_button" "vol" {
  activity_id = ucremote_activity.a.id
  button      = "VOLUME_UP"
  short_press = %[8]s
  %[9]s
}

resource "ucremote_activity_button" "mute" {
  activity_id = ucremote_activity.a.id
  button      = "MUTE"
  short_press = %[10]s
}

resource "ucremote_activity_page" "p" {
  activity_id = ucremote_activity.a.id
  name        = "Controls"
  items = [
    { type = "text", text = %[11]q, x = 0, y = 0, width = 2, command = %[12]s },
    { type = "text", text = "Start", x = 2, y = 0, command = { entity_id = ucremote_macro.m.id, cmd_id = "macro.run" } },
    { type = "icon", icon = "uc:power-on", x = 0, y = 1, height = 2 },
  ]
}
`, name, accTV, send(accTV, "POWER_ON", 1), send(accTV, "INPUT_HDMI1", 2), strings.Join(members, ", "), on,
		send(accTV, "POWER_OFF", 1), send(accTV, "VOL_UP", 1), long, send(accTV, "MUTE", 1), pageText, send(accTV, "POWER_ON", 1))
}

func TestAccLifecycle(t *testing.T) {
	accSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		CheckDestroy:             checkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fullConfig("Acc Lifecycle", []string{accTV, "macro"}, false, true, "Power"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ucremote_activity.a", "entity_ids.#", "2"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "on_sequence.#", "3"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "on_sequence.1.delay", "750"),
					resource.TestCheckResourceAttr("ucremote_macro.m", "sequence.#", "3"),
					resource.TestCheckResourceAttr("ucremote_activity_button.vol", "long_press.cmd_id", "remote.send"),
					resource.TestCheckResourceAttr("ucremote_activity_page.p", "items.#", "3"),
					resource.TestCheckResourceAttr("ucremote_activity_page.p", "items.2.height", "2"),
					resource.TestCheckResourceAttr("ucremote_activity_page.p", "grid_width", "4"),
					checkLiveSequence("ucremote_activity.a", []string{"command", "delay", "command"}),
				),
			},
			// Same config, membership listed in a different order: a set, so no diff.
			{
				Config:   fullConfig("Acc Lifecycle", []string{"macro", accTV}, false, true, "Power"),
				PlanOnly: true,
			},
			// Reorder steps (exact index-by-index comparison must see it), drop the
			// long press (resource owns both presses: it is cleared), rename a page item.
			{
				Config: fullConfig("Acc Lifecycle 2", []string{accTV, "macro"}, true, false, "Power on"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ucremote_activity.a", "name.en", "Acc Lifecycle 2"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "on_sequence.0.delay", "750"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "on_sequence.1.command.cmd_id", "macro.run"),
					resource.TestCheckNoResourceAttr("ucremote_activity_button.vol", "long_press"),
					resource.TestCheckResourceAttr("ucremote_activity_page.p", "items.0.text", "Power on"),
					checkLiveSequence("ucremote_activity.a", []string{"delay", "command", "command"}),
					checkLiveButton("VOLUME_UP", true, false),
				),
			},
			{ResourceName: "ucremote_activity.a", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"firmware"}},
			{ResourceName: "ucremote_macro.m", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"firmware"}},
			{ResourceName: "ucremote_activity_button.vol", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"firmware"}},
			{ResourceName: "ucremote_activity_button.mute", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"firmware"}},
			{ResourceName: "ucremote_activity_page.p", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"firmware"}},
		},
	})
}

func liveActivity(s *terraform.State) (*client.Activity, error) {
	rs, ok := s.RootModule().Resources["ucremote_activity.a"]
	if !ok {
		return nil, fmt.Errorf("activity not in state")
	}
	var a client.Activity
	if err := simRequest("GET", "/activities/"+rs.Primary.ID, "", "", accKey, nil, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func checkLiveSequence(_ string, types []string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		a, err := liveActivity(s)
		if err != nil {
			return err
		}
		var got []string
		for _, st := range a.Options.Sequences.On {
			got = append(got, st.Type)
		}
		if strings.Join(got, ",") != strings.Join(types, ",") {
			return fmt.Errorf("live on sequence %v, want %v", got, types)
		}
		return nil
	}
}

func checkLiveButton(button string, short, long bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		a, err := liveActivity(s)
		if err != nil {
			return err
		}
		for _, b := range a.Options.ButtonMapping {
			if b.Button == button {
				if (b.ShortPress != nil) != short || (b.LongPress != nil) != long {
					return fmt.Errorf("button %s live short=%v long=%v", button, b.ShortPress != nil, b.LongPress != nil)
				}
				return nil
			}
		}
		return fmt.Errorf("button %s not in live mapping", button)
	}
}

func checkDestroyed(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		switch rs.Type {
		case "ucremote_activity":
			if err := simRequest("GET", "/activities/"+rs.Primary.ID, "", "", accKey, nil, nil); err == nil {
				return fmt.Errorf("activity %s still exists", rs.Primary.ID)
			}
		case "ucremote_macro":
			if err := simRequest("GET", "/macros/"+rs.Primary.ID, "", "", accKey, nil, nil); err == nil {
				return fmt.Errorf("macro %s still exists", rs.Primary.ID)
			}
		}
	}
	return nil
}

// An entity added to the activity in the same apply as a button that uses it
// must not fail the plan (two-pass problem in uc-config).
func TestAccEntityAddedInSameApply(t *testing.T) {
	accSetup(t)
	base := providerBlock() + `
resource "ucremote_activity" "a" {
  name       = { en = "Acc Same Apply" }
  entity_ids = [%s]
}
%s
`
	button := fmt.Sprintf(`
resource "ucremote_activity_button" "b" {
  activity_id = ucremote_activity.a.id
  button      = "CHANNEL_UP"
  short_press = %s
  depends_on  = [ucremote_activity.a]
}`, send(accAVR, "CH_UP", 1))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: fmt.Sprintf(base, fmt.Sprintf("%q", accTV), "")},
			{
				Config: fmt.Sprintf(base, fmt.Sprintf("%q, %q", accTV, accAVR), button),
				Check:  resource.TestCheckResourceAttr("ucremote_activity_button.b", "short_press.entity_id", accAVR),
			},
		},
	})
}

func TestAccCommandValidation(t *testing.T) {
	accSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: providerBlock() + fmt.Sprintf(`
resource "ucremote_activity" "a" {
  name       = { en = "Acc Validation" }
  entity_ids = [%q]
}`, accTV)},
			// Unknown command on an existing member: rejected at plan time.
			{
				Config: providerBlock() + fmt.Sprintf(`
resource "ucremote_activity" "a" {
  name       = { en = "Acc Validation" }
  entity_ids = [%[1]q]
  on_sequence = [{ command = { entity_id = %[1]q, cmd_id = "remote.bogus" } }]
}`, accTV),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`not offered by entity`),
			},
			// Parameter outside the advertised range: rejected at plan time.
			{
				Config: providerBlock() + fmt.Sprintf(`
resource "ucremote_activity" "a" {
  name       = { en = "Acc Validation" }
  entity_ids = [%[1]q]
  on_sequence = [{ command = { entity_id = %[1]q, cmd_id = "remote.send", params = jsonencode({ command = "X", repeat = 99 }) } }]
}`, accTV),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`invalid value 99 for parameter "repeat"`),
			},
			// Command on an entity that is not a member.
			{
				Config: providerBlock() + fmt.Sprintf(`
resource "ucremote_activity" "a" {
  name       = { en = "Acc Validation" }
  entity_ids = [%[1]q]
  on_sequence = [{ command = %[2]s }]
}`, accTV, send(accAVR, "X", 1)),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`not in this activity's entity_ids`),
			},
			// Button with an invalid command on a live member.
			{
				Config: providerBlock() + fmt.Sprintf(`
resource "ucremote_activity" "a" {
  name       = { en = "Acc Validation" }
  entity_ids = [%[1]q]
}
resource "ucremote_activity_button" "b" {
  activity_id = ucremote_activity.a.id
  button      = "MUTE"
  short_press = { entity_id = %[1]q, cmd_id = "remote.nope" }
}`, accTV),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`not offered by entity`),
			},
		},
	})
}

func TestAccReadOnlyRefusesWrites(t *testing.T) {
	accSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "ucremote" {
  host      = %q
  api_key   = %q
  read_only = true
}
resource "ucremote_macro" "m" {
  name       = { en = "Acc ReadOnly" }
  entity_ids = []
}`, accHost, accKey),
			ExpectError: regexp.MustCompile(`read_only`),
		}},
	})
}

func TestAccDataSources(t *testing.T) {
	accSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{{
			Config: providerBlock() + fmt.Sprintf(`
data "ucremote_version" "v" {}
data "ucremote_integrations" "all" {}
data "ucremote_entities" "remotes" {
  entity_type   = "remote"
  name_contains = "acc tv"
}
data "ucremote_entity" "tv" { entity_id = %q }
`, accTV),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ucremote_version.v", "model", "UCR3"),
				resource.TestCheckResourceAttrSet("data.ucremote_version.v", "core"),
				resource.TestCheckResourceAttrSet("data.ucremote_integrations.all", "integrations.#"),
				resource.TestCheckResourceAttr("data.ucremote_entities.remotes", "entities.#", "1"),
				resource.TestCheckResourceAttr("data.ucremote_entities.remotes", "entities.0.entity_id", accTV),
				resource.TestCheckResourceAttr("data.ucremote_entity.tv", "entity_type", "remote"),
				resource.TestCheckResourceAttr("data.ucremote_entity.tv", "has_source_list", "false"),
			),
		}},
	})
}

var _ = context.Background

// firmwareProxy forwards to the simulator but, once bumped, reports a
// different core version on /api/pub/version, as after an auto-update.
type firmwareProxy struct {
	*httptest.Server
	bumped atomic.Bool
}

func newFirmwareProxy(t *testing.T) *firmwareProxy {
	t.Helper()
	target, err := url.Parse(accHost)
	if err != nil {
		t.Fatal(err)
	}
	p := &firmwareProxy{}
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.URL.Path != "/api/pub/version" || !p.bumped.Load() {
			return nil
		}
		var v map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
			return err
		}
		_ = resp.Body.Close()
		v["core"] = fmt.Sprint(v["core"]) + "-updated"
		b, _ := json.Marshal(v)
		resp.Body = io.NopCloser(bytes.NewReader(b))
		resp.ContentLength = int64(len(b))
		resp.Header.Set("Content-Length", fmt.Sprint(len(b)))
		return nil
	}
	p.Server = httptest.NewServer(rp)
	t.Cleanup(p.Close)
	return p
}

// bumpFirmware is a pre-apply plan check that "updates" the remote's
// firmware between plan and apply.
type bumpFirmware struct{ p *firmwareProxy }

func (b bumpFirmware) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	b.p.bumped.Store(true)
}

func TestAccFirmwareChangeBetweenPlanAndApply(t *testing.T) {
	accSetup(t)
	proxy := newFirmwareProxy(t)
	cfg := func(icon string) string {
		return fmt.Sprintf(`
provider "ucremote" {
  host    = %q
  api_key = %q
}
resource "ucremote_macro" "m" {
  name       = { en = "Acc Firmware" }
  icon       = %q
  entity_ids = []
}`, proxy.URL, accKey, icon)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{
				Config: cfg("uc:movie"),
				Check:  resource.TestMatchResourceAttr("ucremote_macro.m", "firmware", regexp.MustCompile(`^core .+, api .+$`)),
			},
			{
				// The saved plan recorded the old firmware; apply must refuse it.
				Config:           cfg("uc:tv"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{bumpFirmware{proxy}}},
				ExpectError:      regexp.MustCompile(`(?s)inconsistent final plan.*firmware`),
			},
			{
				// A fresh plan against the new firmware applies normally.
				Config: cfg("uc:tv"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ucremote_macro.m", "icon", "uc:tv"),
					resource.TestMatchResourceAttr("ucremote_macro.m", "firmware", regexp.MustCompile(`-updated, api `)),
				),
			},
		},
	})
}

// Removing an optional attribute from configuration clears it on the remote
// (or resets it to the remote's default), rather than leaving it in place.
func TestAccRemovingAttributesClearsThem(t *testing.T) {
	accSetup(t)
	full := providerBlock() + `
resource "ucremote_macro" "m" {
  name        = { en = "Acc Clear Macro" }
  icon        = "uc:movie"
  description = { en = "macro description" }
  entity_ids  = []
}
resource "ucremote_activity" "a" {
  name          = { en = "Acc Clear" }
  icon          = "uc:tv"
  description   = { en = "activity description" }
  entity_ids    = []
  prevent_sleep = true
  ready_check   = false
}
resource "ucremote_activity_page" "p" {
  activity_id = ucremote_activity.a.id
  name        = "Named page"
}`
	bare := providerBlock() + `
resource "ucremote_macro" "m" {
  name       = { en = "Acc Clear Macro" }
  entity_ids = []
}
resource "ucremote_activity" "a" {
  name       = { en = "Acc Clear" }
  entity_ids = []
}
resource "ucremote_activity_page" "p" {
  activity_id = ucremote_activity.a.id
}`
	liveCleared := func(s *terraform.State) error {
		var a, m map[string]any
		if err := simRequest("GET", "/activities/"+s.RootModule().Resources["ucremote_activity.a"].Primary.ID, "", "", accKey, nil, &a); err != nil {
			return err
		}
		if err := simRequest("GET", "/macros/"+s.RootModule().Resources["ucremote_macro.m"].Primary.ID, "", "", accKey, nil, &m); err != nil {
			return err
		}
		for kind, d := range map[string]map[string]any{"activity": a, "macro": m} {
			if v, ok := d["icon"]; ok && v != "" && v != nil {
				return fmt.Errorf("%s icon still %v on the remote", kind, v)
			}
			if v, ok := d["description"].(map[string]any); ok && len(v) > 0 {
				return fmt.Errorf("%s description still %v on the remote", kind, v)
			}
		}
		opts, _ := a["options"].(map[string]any)
		if opts["prevent_sleep"] == true || opts["ready_check"] == false {
			return fmt.Errorf("activity flags not reset to defaults: prevent_sleep=%v ready_check=%v", opts["prevent_sleep"], opts["ready_check"])
		}
		return nil
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{
				Config: full,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ucremote_activity.a", "icon", "uc:tv"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "prevent_sleep", "true"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "ready_check", "false"),
					resource.TestCheckResourceAttr("ucremote_macro.m", "description.en", "macro description"),
					resource.TestCheckResourceAttr("ucremote_activity_page.p", "name", "Named page"),
				),
			},
			{
				Config: bare,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("ucremote_activity.a", "icon"),
					resource.TestCheckNoResourceAttr("ucremote_activity.a", "description.%"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "prevent_sleep", "false"),
					resource.TestCheckResourceAttr("ucremote_activity.a", "ready_check", "true"),
					resource.TestCheckNoResourceAttr("ucremote_macro.m", "icon"),
					resource.TestCheckNoResourceAttr("ucremote_macro.m", "description.%"),
					resource.TestCheckNoResourceAttr("ucremote_activity_page.p", "name"),
					liveCleared,
				),
			},
			// The bare configuration is stable: a second plan is empty
			// (the framework checks this after every step).
			{Config: bare, PlanOnly: true},
		},
	})
}
