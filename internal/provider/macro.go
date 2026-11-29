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
	"github.com/bpolly/terraform-provider-ucremote/internal/model"
)

var (
	_ resource.ResourceWithImportState = (*macroResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*macroResource)(nil)
)

// NewMacroResource returns the ucremote_macro resource.
func NewMacroResource() resource.Resource { return &macroResource{} }

type macroResource struct{ data *providerData }

type macroModel struct {
	ID          types.String `tfsdk:"id"`
	Firmware    types.String `tfsdk:"firmware"`
	Name        types.Map    `tfsdk:"name"`
	Icon        types.String `tfsdk:"icon"`
	Description types.Map    `tfsdk:"description"`
	EntityIDs   types.Set    `tfsdk:"entity_ids"`
	Sequence    types.List   `tfsdk:"sequence"`
}

func (r *macroResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_macro"
}

func (r *macroResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A macro: a named command sequence that activities, buttons and pages can run with `macro.run`.",
		Attributes: map[string]schema.Attribute{
			"firmware": firmwareAttribute(),
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "Macro entity ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name":        schema.MapAttribute{ElementType: types.StringType, Required: true, Description: "Localised names keyed by language code."},
			"icon":        iconAttribute("Icon identifier."),
			"description": descriptionAttribute(),
			"entity_ids": schema.SetAttribute{
				ElementType: types.StringType, Required: true,
				Description: "Member entities (a set; order is canonicalised by the remote). Every entity used in the sequence must be a member.",
			},
			"sequence": sequenceAttribute("Steps run by the macro."),
		},
	}
}

func (r *macroResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureData(req.ProviderData, &resp.Diagnostics)
}

func (r *macroResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *macroResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !planHasChanges(req) || r.data == nil || r.data.client == nil {
		return
	}
	planFirmware(ctx, r.data, resp, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var plan macroModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	vc := validationContext{Kind: "macro", MembersAuthoritative: true}
	if !plan.EntityIDs.IsUnknown() && !setHasUnknown(plan.EntityIDs) {
		ids, d := setStrings(ctx, plan.EntityIDs)
		resp.Diagnostics.Append(d...)
		vc.Members = ids
		for _, el := range plan.EntityIDs.Elements() {
			if el.IsUnknown() {
				vc.Members = nil
			}
		}
	}
	if !plan.ID.IsUnknown() && !plan.ID.IsNull() {
		live, err := r.data.client.GetMacro(ctx, plan.ID.ValueString())
		if err != nil && !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Cannot read macro", err.Error())
			return
		}
		if live != nil {
			vc.Live = live.Options.IncludedEntities
			vc.LiveKeys = liveCommandKeys(nil, live)
		}
	}
	steps, d := stepsFromList(ctx, plan.Sequence)
	resp.Diagnostics.Append(d...)
	validateCommands(ctx, r.data, vc, stepCommands(path.Root("sequence"), steps), &resp.Diagnostics)
}

func (r *macroResource) desired(ctx context.Context, plan macroModel) (map[string]any, map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	top := map[string]any{}
	name, d := mapStrings(ctx, plan.Name)
	diags.Append(d...)
	top["name"] = name
	// Omitted icon/description are cleared: Core clears icon with "" and
	// description with {} (null is ignored).
	switch {
	case plan.Icon.IsNull():
		top["icon"] = ""
	case !plan.Icon.IsUnknown():
		top["icon"] = plan.Icon.ValueString()
	}
	switch {
	case plan.Description.IsNull():
		top["description"] = map[string]string{}
	case !plan.Description.IsUnknown():
		desc, d := mapStrings(ctx, plan.Description)
		diags.Append(d...)
		top["description"] = desc
	}
	ids, d := setStrings(ctx, plan.EntityIDs)
	diags.Append(d...)
	if ids == nil {
		ids = []string{}
	}
	steps, d := stepsFromList(ctx, plan.Sequence)
	diags.Append(d...)
	api, err := stepsToAPI(steps)
	if err != nil {
		diags.AddError("Invalid sequence", err.Error())
	}
	return top, map[string]any{"entity_ids": ids, "sequence": api}, diags
}

func (r *macroResource) write(ctx context.Context, id string, top, opts map[string]any) error {
	live, err := r.data.client.GetMacroRaw(ctx, id)
	if err != nil {
		return err
	}
	return r.data.client.UpdateMacro(ctx, id, model.BuildPatch(live, top, opts))
}

func (r *macroResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan macroModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	top, opts, d := r.desired(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	createReq := map[string]any{"name": top["name"], "options": map[string]any{"entity_ids": opts["entity_ids"]}}
	if v, ok := top["icon"].(string); ok && v != "" {
		createReq["icon"] = v
	}
	if v, ok := top["description"].(map[string]string); ok && len(v) > 0 {
		createReq["description"] = v
	}
	created, err := r.data.client.CreateMacro(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Cannot create macro", err.Error())
		return
	}
	id := created.EntityID
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	if err := r.write(ctx, id, top, opts); err != nil {
		resp.Diagnostics.AddError("Cannot configure macro", err.Error())
		return
	}
	r.readInto(ctx, id, &plan, &resp.State, &resp.Diagnostics)
}

func (r *macroResource) readInto(ctx context.Context, id string, prior *macroModel, st stateSetter, diags *diag.Diagnostics) {
	m, err := r.data.client.GetMacro(ctx, id)
	if err != nil {
		diags.AddError("Cannot read macro after write", err.Error())
		return
	}
	out := *prior
	diags.Append(macroToState(ctx, m, &out)...)
	diags.Append(st.Set(ctx, &out)...)
}

func macroToState(ctx context.Context, m *client.Macro, out *macroModel) diag.Diagnostics {
	var diags diag.Diagnostics
	out.ID = types.StringValue(m.EntityID)
	out.Name = langMap(m.Name)
	out.Icon = nonEmptyString(m.Icon)
	out.Description = langMapOrNull(m.Description)
	out.EntityIDs = stringSet(m.EntityIDs())
	prior, d := stepsFromList(ctx, out.Sequence)
	diags.Append(d...)
	var err error
	if out.Sequence, err = stepsToList(m.Options.Sequence, prior); err != nil {
		diags.AddError("Unsupported macro sequence", err.Error())
	}
	return diags
}

func (r *macroResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state macroModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m, err := r.data.client.GetMacro(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read macro", err.Error())
		return
	}
	resp.Diagnostics.Append(macroToState(ctx, m, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *macroResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan macroModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	top, opts, d := r.desired(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.ID.ValueString()
	if err := r.write(ctx, id, top, opts); err != nil {
		resp.Diagnostics.AddError("Cannot update macro", err.Error())
		return
	}
	r.readInto(ctx, id, &plan, &resp.State, &resp.Diagnostics)
}

func (r *macroResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state macroModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if err := r.data.client.DeleteMacro(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Cannot delete macro", err.Error())
	}
}
