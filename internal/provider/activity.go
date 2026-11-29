package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
	"github.com/bpolly/terraform-provider-ucremote/internal/model"
)

var (
	_ resource.ResourceWithImportState = (*activityResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*activityResource)(nil)
)

// NewActivityResource returns the ucremote_activity resource.
func NewActivityResource() resource.Resource { return &activityResource{} }

type activityResource struct{ data *providerData }

type activityModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.Map    `tfsdk:"name"`
	Icon         types.String `tfsdk:"icon"`
	Description  types.Map    `tfsdk:"description"`
	EntityIDs    types.Set    `tfsdk:"entity_ids"`
	PreventSleep types.Bool   `tfsdk:"prevent_sleep"`
	ReadyCheck   types.Bool   `tfsdk:"ready_check"`
	TouchSlider  types.Object `tfsdk:"touch_slider"`
	OnSequence   types.List   `tfsdk:"on_sequence"`
	OffSequence  types.List   `tfsdk:"off_sequence"`
}

type touchSliderModel struct {
	Enabled  types.Bool   `tfsdk:"enabled"`
	EntityID types.String `tfsdk:"entity_id"`
	Feature  types.String `tfsdk:"feature"`
}

var touchSliderAttrTypes = map[string]attr.Type{
	"enabled":   types.BoolType,
	"entity_id": types.StringType,
	"feature":   types.StringType,
}

func (r *activityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_activity"
}

func (r *activityResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An activity: its entity membership, options and on/off sequences. Button mappings and pages are managed by `ucremote_activity_button` and `ucremote_activity_page`. Fields this resource does not model (e.g. `error_policy`, `voice_assistant`) are preserved on update.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "Activity entity ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.MapAttribute{
				ElementType: types.StringType,
				Required:    true,
				Description: "Localised names keyed by language code, e.g. `{ en = \"Watch TV\" }`.",
			},
			"icon": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Icon identifier, e.g. `uc:tv` or `custom:file.png`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.MapAttribute{
				ElementType:   types.StringType,
				Optional:      true,
				Computed:      true,
				Description:   "Localised descriptions keyed by language code.",
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"entity_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Required:    true,
				Description: "Member entities. A set: the remote canonicalises the order, so reordering never causes a diff. Every entity used by a sequence, button or page must be a member.",
			},
			"prevent_sleep": schema.BoolAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Prevent the remote from sleeping while the activity is on.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"ready_check": schema.BoolAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Check that sequence entities are available before running on/off sequences.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"touch_slider": schema.SingleNestedAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Remote 3 touch slider. Omit to leave unchanged.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
				Attributes: map[string]schema.Attribute{
					"enabled":   schema.BoolAttribute{Required: true, Description: "Enable the touch slider."},
					"entity_id": schema.StringAttribute{Optional: true, Description: "Target entity (must be a member). Omit for the default slider feature."},
					"feature":   schema.StringAttribute{Optional: true, Description: "Target entity feature. Omit for the entity's default."},
				},
			},
			"on_sequence":  sequenceAttribute("Steps run when the activity starts."),
			"off_sequence": sequenceAttribute("Steps run when the activity stops."),
		},
	}
}

func (r *activityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureData(req.ProviderData, &resp.Diagnostics)
}

func (r *activityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *activityResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !planHasChanges(req) || r.data == nil || r.data.client == nil {
		return
	}
	var plan activityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	recordFirmware(ctx, r.data, resp.Private, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	vc := validationContext{Kind: "activity", MembersAuthoritative: true}
	if !plan.EntityIDs.IsUnknown() && !setHasUnknown(plan.EntityIDs) {
		ids, d := setStrings(ctx, plan.EntityIDs)
		resp.Diagnostics.Append(d...)
		vc.Members = ids
		for _, el := range plan.EntityIDs.Elements() {
			if el.IsUnknown() {
				vc.Members = nil // some members unknown until apply
				break
			}
		}
	}
	if !plan.ID.IsUnknown() && !plan.ID.IsNull() {
		live, err := r.data.client.GetActivity(ctx, plan.ID.ValueString())
		if err != nil && !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Cannot read activity", err.Error())
			return
		}
		if live != nil {
			vc.Live = live.Options.IncludedEntities
			vc.LiveKeys = liveCommandKeys(live, nil)
		}
	}
	var cmds []plannedCommand
	for _, seq := range []struct {
		name string
		list types.List
	}{{"on_sequence", plan.OnSequence}, {"off_sequence", plan.OffSequence}} {
		steps, d := stepsFromList(ctx, seq.list)
		resp.Diagnostics.Append(d...)
		cmds = append(cmds, stepCommands(path.Root(seq.name), steps)...)
	}
	if !plan.TouchSlider.IsUnknown() && !plan.TouchSlider.IsNull() {
		var ts touchSliderModel
		resp.Diagnostics.Append(plan.TouchSlider.As(ctx, &ts, basetypes.ObjectAsOptions{})...)
		if !ts.EntityID.IsNull() && !ts.EntityID.IsUnknown() && vc.Members != nil {
			found := false
			for _, m := range vc.Members {
				found = found || m == ts.EntityID.ValueString()
			}
			if !found {
				resp.Diagnostics.AddAttributeError(path.Root("touch_slider").AtName("entity_id"), "Entity not in activity",
					fmt.Sprintf("touch_slider targets %q, which is not in entity_ids.", ts.EntityID.ValueString()))
			}
		}
	}
	validateCommands(ctx, r.data, vc, cmds, &resp.Diagnostics)
}

// desired builds the top-level and option values to write.
func (r *activityResource) desired(ctx context.Context, plan activityModel) (map[string]any, map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	top := map[string]any{}
	name, d := mapStrings(ctx, plan.Name)
	diags.Append(d...)
	top["name"] = name
	if !plan.Icon.IsNull() && !plan.Icon.IsUnknown() {
		top["icon"] = plan.Icon.ValueString()
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		desc, d := mapStrings(ctx, plan.Description)
		diags.Append(d...)
		top["description"] = desc
	}
	opts := map[string]any{}
	ids, d := setStrings(ctx, plan.EntityIDs)
	diags.Append(d...)
	if ids == nil {
		ids = []string{}
	}
	opts["entity_ids"] = ids
	if !plan.PreventSleep.IsNull() && !plan.PreventSleep.IsUnknown() {
		opts["prevent_sleep"] = plan.PreventSleep.ValueBool()
	}
	if !plan.ReadyCheck.IsNull() && !plan.ReadyCheck.IsUnknown() {
		opts["ready_check"] = plan.ReadyCheck.ValueBool()
	}
	if !plan.TouchSlider.IsNull() && !plan.TouchSlider.IsUnknown() {
		var ts touchSliderModel
		diags.Append(plan.TouchSlider.As(ctx, &ts, basetypes.ObjectAsOptions{})...)
		v := map[string]any{"enabled": ts.Enabled.ValueBool()}
		if !ts.EntityID.IsNull() {
			t := map[string]any{"entity_id": ts.EntityID.ValueString()}
			if !ts.Feature.IsNull() {
				t["feature"] = ts.Feature.ValueString()
			}
			v["target"] = t
		}
		opts["touch_slider"] = v
	}
	seqs := map[string]any{}
	for name, list := range map[string]types.List{"on": plan.OnSequence, "off": plan.OffSequence} {
		steps, d := stepsFromList(ctx, list)
		diags.Append(d...)
		api, err := stepsToAPI(steps)
		if err != nil {
			diags.AddError("Invalid "+name+"_sequence", err.Error())
			continue
		}
		seqs[name] = api
	}
	opts["sequences"] = seqs
	return top, opts, diags
}

func (r *activityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan activityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	top, opts, d := r.desired(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	createReq := map[string]any{"name": top["name"], "options": map[string]any{"entity_ids": opts["entity_ids"]}}
	for _, k := range []string{"icon", "description"} {
		if v, ok := top[k]; ok {
			createReq[k] = v
		}
	}
	created, err := r.data.client.CreateActivity(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Cannot create activity", err.Error())
		return
	}
	id := created.EntityID
	// Persist the ID before configuration writes so a failure leaves a
	// tainted resource rather than an orphan on the remote.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	unlock := r.data.client.Lock(id)
	defer unlock()
	if err := r.patch(ctx, id, top, opts); err != nil {
		resp.Diagnostics.AddError("Cannot configure activity", err.Error())
		return
	}
	r.readInto(ctx, id, &plan, &resp.State, &resp.Diagnostics)
}

func (r *activityResource) patch(ctx context.Context, id string, top, opts map[string]any) error {
	live, err := r.data.client.GetActivityRaw(ctx, id)
	if err != nil {
		return err
	}
	return r.data.client.UpdateActivity(ctx, id, model.BuildPatch(live, top, opts))
}

func (r *activityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state activityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.data.client.GetActivity(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read activity", err.Error())
		return
	}
	resp.Diagnostics.Append(activityToState(ctx, a, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *activityResource) readInto(ctx context.Context, id string, prior *activityModel, st stateSetter, diags *diag.Diagnostics) {
	a, err := r.data.client.GetActivity(ctx, id)
	if err != nil {
		diags.AddError("Cannot read activity after write", err.Error())
		return
	}
	m := *prior
	m.ID = types.StringValue(id)
	diags.Append(activityToState(ctx, a, &m)...)
	diags.Append(st.Set(ctx, &m)...)
}

type stateSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}

// activityToState maps a live activity onto the model; prior values guide
// empty-params representation only.
func activityToState(ctx context.Context, a *client.Activity, m *activityModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(a.EntityID)
	m.Name = langMap(a.Name)
	m.Icon = strPtrValue(a.Icon)
	// Core omits an empty description on some versions and returns {} on
	// others; both mean "no description".
	m.Description = langMap(nonNilLang(a.Description))
	m.EntityIDs = stringSet(a.EntityIDs())
	m.PreventSleep = boolPtrValue(a.Options.PreventSleep)
	m.ReadyCheck = boolPtrValue(a.Options.ReadyCheck)
	if ts := a.Options.TouchSlider; ts != nil {
		v := map[string]attr.Value{"enabled": types.BoolValue(ts.Enabled), "entity_id": types.StringNull(), "feature": types.StringNull()}
		if ts.Target != nil {
			v["entity_id"] = types.StringValue(ts.Target.EntityID)
			v["feature"] = strPtrValue(ts.Target.Feature)
		}
		m.TouchSlider = types.ObjectValueMust(touchSliderAttrTypes, v)
	} else {
		m.TouchSlider = types.ObjectNull(touchSliderAttrTypes)
	}
	var on, off []client.Step
	if a.Options.Sequences != nil {
		on, off = a.Options.Sequences.On, a.Options.Sequences.Off
	}
	priorOn, d := stepsFromList(ctx, m.OnSequence)
	diags.Append(d...)
	priorOff, d := stepsFromList(ctx, m.OffSequence)
	diags.Append(d...)
	var err error
	if m.OnSequence, err = stepsToList(on, priorOn); err != nil {
		diags.AddError("Unsupported on sequence", err.Error())
	}
	if m.OffSequence, err = stepsToList(off, priorOff); err != nil {
		diags.AddError("Unsupported off sequence", err.Error())
	}
	return diags
}

func (r *activityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan activityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !checkFirmware(ctx, r.data, req.Private, &resp.Diagnostics) {
		return
	}
	top, opts, d := r.desired(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.ID.ValueString()
	unlock := r.data.client.Lock(id)
	defer unlock()
	if err := r.patch(ctx, id, top, opts); err != nil {
		resp.Diagnostics.AddError("Cannot update activity", err.Error())
		return
	}
	r.readInto(ctx, id, &plan, &resp.State, &resp.Diagnostics)
}

func (r *activityResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state activityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	id := state.ID.ValueString()
	unlock := r.data.client.Lock(id)
	defer unlock()
	if err := r.data.client.DeleteActivity(ctx, id); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Cannot delete activity", err.Error())
	}
}
