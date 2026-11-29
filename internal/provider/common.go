package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
	"github.com/bpolly/terraform-provider-ucremote/internal/model"
)

// ---- shared Terraform models ----

type commandModel struct {
	EntityID types.String         `tfsdk:"entity_id"`
	CmdID    types.String         `tfsdk:"cmd_id"`
	Params   jsontypes.Normalized `tfsdk:"params"`
}

type stepModel struct {
	Delay   types.Int64   `tfsdk:"delay"`
	Command *commandModel `tfsdk:"command"`
}

var commandAttrTypes = map[string]attr.Type{
	"entity_id": types.StringType,
	"cmd_id":    types.StringType,
	"params":    jsontypes.NormalizedType{},
}

var stepAttrTypes = map[string]attr.Type{
	"delay":   types.Int64Type,
	"command": types.ObjectType{AttrTypes: commandAttrTypes},
}

func commandAttributes(entityRequired bool) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"entity_id": schema.StringAttribute{
			Required:    entityRequired,
			Optional:    !entityRequired,
			Description: "Target entity ID. The entity must be a member of the activity/macro (`entity_ids`).",
			Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"cmd_id": schema.StringAttribute{
			Required:    true,
			Description: "Command ID, e.g. `media_player.on`, or a simple command such as `INPUT_GAME`. Validated against the commands the entity advertises.",
			Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"params": schema.StringAttribute{
			CustomType:  jsontypes.NormalizedType{},
			Optional:    true,
			Description: "Command parameters as a JSON object, e.g. `jsonencode({ source = \"HDMI 1\" })`. Omit for commands without parameters.",
			Validators:  []validator.String{jsonObject{}},
		},
	}
}

func sequenceAttribute(desc string) schema.ListNestedAttribute {
	return schema.ListNestedAttribute{
		Optional:    true,
		Computed:    true,
		Description: desc + " Compared exactly, step by step; order matters. Defaults to an empty sequence.",
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"delay": schema.Int64Attribute{
					Optional:    true,
					Description: "Delay step in milliseconds. Set exactly one of `delay` or `command`.",
					Validators: []validator.Int64{
						int64validator.AtLeast(1),
						int64validator.ExactlyOneOf(path.MatchRelative().AtParent().AtName("command")),
					},
				},
				"command": schema.SingleNestedAttribute{
					Optional:    true,
					Description: "Command step.",
					Attributes:  commandAttributes(true),
				},
			},
		},
		Default: listDefaultEmpty(stepAttrTypes),
	}
}

func pressAttribute(desc string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional:    true,
		Description: desc,
		Attributes:  commandAttributes(true),
		Validators: []validator.Object{
			objectvalidator.AtLeastOneOf(path.MatchRoot("short_press"), path.MatchRoot("long_press")),
		},
	}
}

// ---- conversions ----

func commandToAPI(c *commandModel) (*client.Command, error) {
	if c == nil {
		return nil, nil
	}
	out := &client.Command{EntityID: c.EntityID.ValueString(), CmdID: c.CmdID.ValueString()}
	if !c.Params.IsNull() && !c.Params.IsUnknown() {
		p, err := model.ParamsFromJSON(c.Params.ValueString())
		if err != nil {
			return nil, err
		}
		out.Params = p
	}
	return out, nil
}

// commandFromAPI converts a live command; prior is the previous Terraform
// value used to keep an explicit `params = "{}"` stable.
func commandFromAPI(c *client.Command, prior *commandModel) (*commandModel, error) {
	if c == nil {
		return nil, nil
	}
	var priorParams *string
	if prior != nil && !prior.Params.IsNull() && !prior.Params.IsUnknown() {
		s := prior.Params.ValueString()
		priorParams = &s
	}
	s, ok, err := model.KeepEmptyParams(c.Params, priorParams)
	if err != nil {
		return nil, err
	}
	m := &commandModel{CmdID: types.StringValue(c.CmdID), Params: jsontypes.NewNormalizedNull()}
	if c.EntityID != "" {
		m.EntityID = types.StringValue(c.EntityID)
	} else {
		m.EntityID = types.StringNull()
	}
	if ok {
		m.Params = jsontypes.NewNormalizedValue(s)
	}
	return m, nil
}

func commandObject(c *commandModel) types.Object {
	if c == nil {
		return types.ObjectNull(commandAttrTypes)
	}
	return types.ObjectValueMust(commandAttrTypes, map[string]attr.Value{
		"entity_id": c.EntityID,
		"cmd_id":    c.CmdID,
		"params":    c.Params,
	})
}

func objectToCommand(ctx context.Context, o types.Object) (*commandModel, diag.Diagnostics) {
	if o.IsNull() || o.IsUnknown() {
		return nil, nil
	}
	var c commandModel
	d := o.As(ctx, &c, basetypes.ObjectAsOptions{})
	return &c, d
}

func stepsFromList(ctx context.Context, l types.List) ([]stepModel, diag.Diagnostics) {
	if l.IsNull() || l.IsUnknown() {
		return nil, nil
	}
	var out []stepModel
	d := l.ElementsAs(ctx, &out, false)
	return out, d
}

func stepsToAPI(steps []stepModel) ([]client.Step, error) {
	out := make([]client.Step, 0, len(steps))
	for i, s := range steps {
		switch {
		case s.Command != nil:
			c, err := commandToAPI(s.Command)
			if err != nil {
				return nil, fmt.Errorf("step %d: %w", i, err)
			}
			out = append(out, client.Step{Type: "command", Command: c})
		case !s.Delay.IsNull():
			d := s.Delay.ValueInt64()
			out = append(out, client.Step{Type: "delay", Delay: &d})
		default:
			return nil, fmt.Errorf("step %d: set exactly one of delay or command", i)
		}
	}
	return out, nil
}

// stepsToList converts a live sequence exactly. prior (same index) only
// influences how empty params are represented.
func stepsToList(live []client.Step, prior []stepModel) (types.List, error) {
	elems := make([]attr.Value, 0, len(live))
	for i, s := range live {
		var p *commandModel
		if i < len(prior) {
			p = prior[i].Command
		}
		delay := types.Int64Null()
		cmd := types.ObjectNull(commandAttrTypes)
		switch {
		case s.Command != nil:
			c, err := commandFromAPI(s.Command, p)
			if err != nil {
				return types.ListNull(types.ObjectType{AttrTypes: stepAttrTypes}), err
			}
			cmd = commandObject(c)
		case s.Delay != nil:
			delay = types.Int64Value(*s.Delay)
		default:
			return types.ListNull(types.ObjectType{AttrTypes: stepAttrTypes}), fmt.Errorf("step %d has unsupported type %q", i, s.Type)
		}
		elems = append(elems, types.ObjectValueMust(stepAttrTypes, map[string]attr.Value{"delay": delay, "command": cmd}))
	}
	return types.ListValueMust(types.ObjectType{AttrTypes: stepAttrTypes}, elems), nil
}

func stringSet(ids []string) types.Set {
	elems := make([]attr.Value, 0, len(ids))
	for _, id := range ids {
		elems = append(elems, types.StringValue(id))
	}
	return types.SetValueMust(types.StringType, elems)
}

func setStrings(ctx context.Context, s types.Set) ([]string, diag.Diagnostics) {
	if s.IsNull() || s.IsUnknown() || setHasUnknown(s) {
		return nil, nil
	}
	var out []string
	d := s.ElementsAs(ctx, &out, false)
	return out, d
}

func langMap(m map[string]string) types.Map {
	if m == nil {
		return types.MapNull(types.StringType)
	}
	elems := map[string]attr.Value{}
	for k, v := range m {
		elems[k] = types.StringValue(v)
	}
	return types.MapValueMust(types.StringType, elems)
}

func mapStrings(ctx context.Context, m types.Map) (map[string]string, diag.Diagnostics) {
	if m.IsNull() || m.IsUnknown() {
		return nil, nil
	}
	out := map[string]string{}
	d := m.ElementsAs(ctx, &out, false)
	return out, d
}

func strPtrValue(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// ---- configure helpers ----

func configureData(raw any, diags *diag.Diagnostics) *providerData {
	if raw == nil {
		return nil
	}
	d, ok := raw.(*providerData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("got %T", raw))
		return nil
	}
	return d
}

func requireClient(d *providerData, diags *diag.Diagnostics) bool {
	if d == nil || d.client == nil {
		diags.AddError("Provider not configured", "The ucremote provider has no host/api_key yet (unknown values in the provider block?).")
		return false
	}
	return true
}

// splitID splits "<activity_id>/<child>" import IDs. Activity IDs never
// contain '/', so the first slash separates them.
func splitID(id, what string) (string, string, error) {
	i := strings.Index(id, "/")
	if i <= 0 || i == len(id)-1 {
		return "", "", fmt.Errorf("import ID must be <activity_id>/<%s>, got %q", what, id)
	}
	return id[:i], id[i+1:], nil
}

// ---- firmware guard via private state ----

// firmwareAttribute is the remote's firmware as of the last plan that changed
// this resource. Terraform plans every resource again during apply; if the
// remote updated itself in between, the value differs from the saved plan and
// Terraform refuses to apply ("Provider produced inconsistent final plan").
func firmwareAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed: true,
		Description: "Remote firmware (`core <version>, api <version>`) when this resource was last planned for a change. " +
			"If the remote updates its firmware between `terraform plan` and `terraform apply`, Terraform stops with " +
			"\"Provider produced inconsistent final plan\" for `firmware`; run `terraform plan` again and review it. " +
			"Empty after import until the next change.",
	}
}

// planFirmware sets the planned firmware attribute for a create or update.
func planFirmware(ctx context.Context, d *providerData, resp *resource.ModifyPlanResponse, diags *diag.Diagnostics) {
	v, err := d.client.Version(ctx)
	if err != nil {
		diags.AddError("Cannot reach remote", err.Error())
		return
	}
	diags.Append(resp.Plan.SetAttribute(ctx, path.Root("firmware"), fmt.Sprintf("core %s, api %s", v.Core, v.API))...)
}

// planHasChanges reports whether a ModifyPlan request is a create/update.
func planHasChanges(req resource.ModifyPlanRequest) bool {
	return !req.Plan.Raw.IsNull() && !req.Plan.Raw.Equal(req.State.Raw)
}

func pathRoot(name string) path.Path { return path.Root(name) }

func setHasUnknown(s types.Set) bool {
	for _, el := range s.Elements() {
		if el.IsUnknown() {
			return true
		}
	}
	return false
}

// langMapOrNull maps an absent or empty localised map to null. Core omits an
// empty description on some versions and returns {} on others.
func langMapOrNull(m map[string]string) types.Map {
	if len(m) == 0 {
		return types.MapNull(types.StringType)
	}
	return langMap(m)
}

// nonEmptyString maps an absent or empty string to null.
func nonEmptyString(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// iconAttribute is an optional icon. Omitting it clears the icon.
func iconAttribute(desc string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional:    true,
		Description: desc + " Omit to clear.",
		Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
	}
}

// descriptionAttribute is an optional localised description. Omitting it
// clears the description.
func descriptionAttribute() schema.MapAttribute {
	return schema.MapAttribute{
		ElementType: types.StringType,
		Optional:    true,
		Description: "Localised descriptions keyed by language code. Omit to clear.",
		Validators:  []validator.Map{mapvalidator.SizeAtLeast(1)},
	}
}

// jsonObject rejects params that are valid JSON but not an object (for
// example "null" or "[1]"), so the mistake surfaces at plan, not apply.
type jsonObject struct{}

func (jsonObject) Description(context.Context) string         { return "must be a JSON object" }
func (jsonObject) MarkdownDescription(context.Context) string { return "must be a JSON object" }

func (jsonObject) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := model.ParamsFromJSON(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid params", err.Error())
	}
}
