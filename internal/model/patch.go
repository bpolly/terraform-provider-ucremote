package model

import "github.com/bpolly/terraform-provider-ucremote/internal/client"

// readOnlyOptions are activity/macro option fields that Core returns but
// rejects or ignores on PATCH.
var readOnlyOptions = []string{"included_entities", "editable", "activity_group", "button_mapping", "user_interface"}

// BuildPatch mirrors uc-config engine.update for activities and macros: it
// starts from the live document's options (so fields this provider does not
// model, e.g. error_policy or voice_assistant, are preserved), overlays the
// desired option keys, strips read-only fields, and keeps only the writable
// top-level properties. desiredTop holds name/icon/description (nil values
// are omitted).
func BuildPatch(live map[string]any, desiredTop map[string]any, desiredOptions map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range desiredTop {
		if v != nil {
			out[k] = v
		}
	}
	opts := map[string]any{}
	if lo, ok := live["options"].(map[string]any); ok {
		for k, v := range lo {
			opts[k] = v
		}
	}
	for k, v := range desiredOptions {
		if v == nil {
			continue
		}
		opts[k] = v
	}
	out["options"] = opts
	client.StripReadOnly(out)
	return out
}

// ReadOnlyOptions lists the stripped option fields (for docs and tests).
func ReadOnlyOptions() []string { return append([]string{}, readOnlyOptions...) }
