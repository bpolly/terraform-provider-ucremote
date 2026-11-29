package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

var (
	_ resource.ResourceWithImportState = (*buttonResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*buttonResource)(nil)
)

// NewActivityButtonResource returns the ucremote_activity_button resource.
func NewActivityButtonResource() resource.Resource { return &buttonResource{} }

type buttonResource struct{ data *providerData }

type buttonModel struct {
	ID         types.String `tfsdk:"id"`
	Firmware   types.String `tfsdk:"firmware"`
	ActivityID types.String `tfsdk:"activity_id"`
	Button     types.String `tfsdk:"button"`
	ShortPress types.Object `tfsdk:"short_press"`
	LongPress  types.Object `tfsdk:"long_press"`
}

func (r *buttonResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_activity_button"
}

func (r *buttonResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One physical button mapping of an activity. The resource owns both presses of the button: an omitted press is cleared. Destroying it unmaps the button.",
		Attributes: map[string]schema.Attribute{
			"firmware": firmwareAttribute(),
			"id": schema.StringAttribute{
				Computed: true, Description: "`<activity_id>/<button>`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"activity_id": schema.StringAttribute{
				Required: true, Description: "Activity entity ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"button": schema.StringAttribute{
				Required: true, Description: "Physical button ID, e.g. `VOLUME_UP`, `DPAD_MIDDLE`, `POWER`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"short_press": pressAttribute("Command sent on a short press."),
			"long_press":  pressAttribute("Command sent on a long press."),
		},
	}
}

func (r *buttonResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureData(req.ProviderData, &resp.Diagnostics)
}

func (r *buttonResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	act, btn, err := splitID(req.ID, "button")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("activity_id"), act)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("button"), btn)...)
}

func (r *buttonResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !planHasChanges(req) || r.data == nil || r.data.client == nil {
		return
	}
	planFirmware(ctx, r.data, resp, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var plan buttonModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.ActivityID.IsUnknown() {
		return
	}
	var cmds []plannedCommand
	for _, p := range []struct {
		name string
		obj  types.Object
	}{{"short_press", plan.ShortPress}, {"long_press", plan.LongPress}} {
		c, d := objectToCommand(ctx, p.obj)
		resp.Diagnostics.Append(d...)
		if pc, ok := toPlanned(path.Root(p.name), c); ok {
			cmds = append(cmds, pc)
		}
	}
	validateChildCommands(ctx, r.data, plan.ActivityID.ValueString(), cmds, &resp.Diagnostics)
}

// validateChildCommands validates commands of a button/page against the
// parent activity's live membership. Entities not yet members are deferred:
// the ucremote_activity resource may add them earlier in the same apply.
func validateChildCommands(ctx context.Context, d *providerData, activityID string, cmds []plannedCommand, diags *diag.Diagnostics) {
	if len(cmds) == 0 {
		return
	}
	a, err := d.client.GetActivity(ctx, activityID)
	if client.IsNotFound(err) {
		return // activity created in this apply
	}
	if err != nil {
		diags.AddError("Cannot read activity", err.Error())
		return
	}
	vc := validationContext{
		Kind:     "activity",
		Members:  a.EntityIDs(),
		Live:     a.Options.IncludedEntities,
		LiveKeys: liveCommandKeys(a, nil),
	}
	validateCommands(ctx, d, vc, cmds, diags)
}

func (r *buttonResource) apply(ctx context.Context, plan *buttonModel, priorExists bool, diags *diag.Diagnostics) {
	act, btn := plan.ActivityID.ValueString(), plan.Button.ValueString()
	unlock := r.data.client.Lock(act)
	defer unlock()
	short, d := objectToCommand(ctx, plan.ShortPress)
	diags.Append(d...)
	long, d := objectToCommand(ctx, plan.LongPress)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	body := map[string]any{}
	for name, c := range map[string]*commandModel{"short_press": short, "long_press": long} {
		if c == nil {
			continue
		}
		api, err := commandToAPI(c)
		if err != nil {
			diags.AddAttributeError(path.Root(name).AtName("params"), "Invalid params", err.Error())
			return
		}
		body[name] = api
	}
	if err := r.data.client.SetButton(ctx, act, btn, body); err != nil {
		diags.AddError("Cannot set button mapping", err.Error())
		return
	}
	// The resource owns both presses: clear any press not in configuration
	// (e.g. one added on the remote or dropped from config).
	live, err := r.data.client.GetButton(ctx, act, btn)
	if err != nil {
		diags.AddError("Cannot read button mapping", err.Error())
		return
	}
	for name, c := range map[string]*commandModel{"short_press": short, "long_press": long} {
		livePress := live.ShortPress
		if name == "long_press" {
			livePress = live.LongPress
		}
		if c == nil && livePress != nil {
			if err := r.data.client.ClearButtonPress(ctx, act, btn, name); err != nil {
				diags.AddError("Cannot clear "+name, err.Error())
				return
			}
		}
	}
	plan.ID = types.StringValue(act + "/" + btn)
	r.read(ctx, plan, diags)
}

// read refreshes plan/state from the remote. Returns false if unmapped.
func (r *buttonResource) read(ctx context.Context, m *buttonModel, diags *diag.Diagnostics) bool {
	b, err := r.data.client.GetButton(ctx, m.ActivityID.ValueString(), m.Button.ValueString())
	if client.IsNotFound(err) {
		return false
	}
	if err != nil {
		diags.AddError("Cannot read button mapping", err.Error())
		return false
	}
	if b.ShortPress == nil && b.LongPress == nil {
		return false
	}
	priorShort, d := objectToCommand(ctx, m.ShortPress)
	diags.Append(d...)
	priorLong, d := objectToCommand(ctx, m.LongPress)
	diags.Append(d...)
	s, err := commandFromAPI(b.ShortPress, priorShort)
	if err != nil {
		diags.AddError("Cannot decode short_press", err.Error())
	}
	l, err := commandFromAPI(b.LongPress, priorLong)
	if err != nil {
		diags.AddError("Cannot decode long_press", err.Error())
	}
	m.ShortPress = commandObject(s)
	m.LongPress = commandObject(l)
	m.ID = types.StringValue(m.ActivityID.ValueString() + "/" + m.Button.ValueString())
	return true
}

func (r *buttonResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan buttonModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *buttonResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state buttonModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.read(ctx, &state, &resp.Diagnostics) {
		if !resp.Diagnostics.HasError() {
			resp.State.RemoveResource(ctx)
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *buttonResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan buttonModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	r.apply(ctx, &plan, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *buttonResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state buttonModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	act := state.ActivityID.ValueString()
	unlock := r.data.client.Lock(act)
	defer unlock()
	if err := r.data.client.ClearButton(ctx, act, state.Button.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Cannot clear button mapping", err.Error())
	}
}
