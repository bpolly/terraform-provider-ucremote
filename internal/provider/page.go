package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
	"github.com/bpolly/terraform-provider-ucremote/internal/model"
)

var (
	_ resource.ResourceWithImportState      = (*pageResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*pageResource)(nil)
	_ resource.ResourceWithConfigValidators = (*pageResource)(nil)
)

// NewActivityPageResource returns the ucremote_activity_page resource.
func NewActivityPageResource() resource.Resource { return &pageResource{} }

type pageResource struct{ data *providerData }

type pageModel struct {
	ID         types.String `tfsdk:"id"`
	Firmware   types.String `tfsdk:"firmware"`
	ActivityID types.String `tfsdk:"activity_id"`
	PageID     types.String `tfsdk:"page_id"`
	Name       types.String `tfsdk:"name"`
	GridWidth  types.Int64  `tfsdk:"grid_width"`
	GridHeight types.Int64  `tfsdk:"grid_height"`
	Items      types.List   `tfsdk:"items"`
}

type itemModel struct {
	Type          types.String  `tfsdk:"type"`
	Text          types.String  `tfsdk:"text"`
	Icon          types.String  `tfsdk:"icon"`
	MediaPlayerID types.String  `tfsdk:"media_player_id"`
	SelectID      types.String  `tfsdk:"select_id"`
	SensorID      types.String  `tfsdk:"sensor_id"`
	X             types.Int64   `tfsdk:"x"`
	Y             types.Int64   `tfsdk:"y"`
	Width         types.Int64   `tfsdk:"width"`
	Height        types.Int64   `tfsdk:"height"`
	Command       *commandModel `tfsdk:"command"`
}

var itemAttrTypes = map[string]attr.Type{
	"type":            types.StringType,
	"text":            types.StringType,
	"icon":            types.StringType,
	"media_player_id": types.StringType,
	"select_id":       types.StringType,
	"sensor_id":       types.StringType,
	"x":               types.Int64Type,
	"y":               types.Int64Type,
	"width":           types.Int64Type,
	"height":          types.Int64Type,
	"command":         types.ObjectType{AttrTypes: commandAttrTypes},
}

// ConfigValidators rejects a half-specified grid at plan time.
func (r *pageResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.RequiredTogether(path.MatchRoot("grid_width"), path.MatchRoot("grid_height")),
	}
}

func (r *pageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_activity_page"
}

func (r *pageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One user interface page of an activity, with its grid items. Page order on the remote is not managed (new pages are appended).",
		Attributes: map[string]schema.Attribute{
			"firmware": firmwareAttribute(),
			"id": schema.StringAttribute{
				Computed: true, Description: "`<activity_id>/<page_id>`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"activity_id": schema.StringAttribute{
				Required: true, Description: "Activity entity ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"page_id": schema.StringAttribute{
				Computed: true, Description: "Page ID assigned by the remote (`main` for the default page).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Optional: true, Description: "Page name. Omit to clear.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"grid_width": schema.Int64Attribute{
				Optional: true, Computed: true, Description: "Grid columns (Remote 3 default 4).",
				Validators:    []validator.Int64{int64validator.AtLeast(1)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"grid_height": schema.Int64Attribute{
				Optional: true, Computed: true, Description: "Grid rows (Remote 3 default 6).",
				Validators:    []validator.Int64{int64validator.AtLeast(1)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"items": schema.ListNestedAttribute{
				Optional: true, Computed: true,
				Description: "Grid items, in the order the remote stores them.",
				Default:     listDefaultEmpty(itemAttrTypes),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							Required: true, Description: "`text`, `icon`, `media_player`, `select` or `sensor`.",
							Validators: []validator.String{stringvalidator.OneOf("text", "icon", "media_player", "select", "sensor")},
						},
						"text":            schema.StringAttribute{Optional: true, Description: "Label for `text` items (1-50 chars).", Validators: []validator.String{stringvalidator.LengthBetween(1, 50)}},
						"icon":            schema.StringAttribute{Optional: true, Description: "Icon for `icon` items."},
						"media_player_id": schema.StringAttribute{Optional: true, Description: "Media player entity for `media_player` items."},
						"select_id":       schema.StringAttribute{Optional: true, Description: "Select entity for `select` items."},
						"sensor_id":       schema.StringAttribute{Optional: true, Description: "Sensor entity for `sensor` items."},
						"x":               schema.Int64Attribute{Required: true, Description: "0-based column.", Validators: []validator.Int64{int64validator.AtLeast(0)}},
						"y":               schema.Int64Attribute{Required: true, Description: "0-based row.", Validators: []validator.Int64{int64validator.AtLeast(0)}},
						"width":           schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1), Description: "Columns spanned (default 1)."},
						"height":          schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1), Description: "Rows spanned (default 1)."},
						"command": schema.SingleNestedAttribute{
							Optional: true, Description: "Command for `text`/`icon` items.",
							Attributes: commandAttributes(true),
						},
					},
				},
			},
		},
	}
}

func (r *pageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = configureData(req.ProviderData, &resp.Diagnostics)
}

func (r *pageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	act, page, err := splitID(req.ID, "page_id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("activity_id"), act)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("page_id"), page)...)
}

func (r *pageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !planHasChanges(req) || r.data == nil || r.data.client == nil {
		return
	}
	planFirmware(ctx, r.data, resp, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var plan pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.ActivityID.IsUnknown() || plan.Items.IsUnknown() {
		return
	}
	var items []itemModel
	resp.Diagnostics.Append(plan.Items.ElementsAs(ctx, &items, false)...)
	var cmds []plannedCommand
	for i, it := range items {
		if pc, ok := toPlanned(path.Root("items").AtListIndex(i).AtName("command"), it.Command); ok {
			cmds = append(cmds, pc)
		}
	}
	validateChildCommands(ctx, r.data, plan.ActivityID.ValueString(), cmds, &resp.Diagnostics)
}

func itemsToAPI(items []itemModel) ([]client.Item, error) {
	out := make([]client.Item, 0, len(items))
	str := func(s types.String) *string {
		if s.IsNull() || s.IsUnknown() {
			return nil
		}
		v := s.ValueString()
		return &v
	}
	for i, it := range items {
		w, h := it.Width.ValueInt64(), it.Height.ValueInt64()
		if it.Width.IsNull() || it.Width.IsUnknown() {
			w = 1
		}
		if it.Height.IsNull() || it.Height.IsUnknown() {
			h = 1
		}
		api := client.Item{
			Type:          it.Type.ValueString(),
			Text:          str(it.Text),
			Icon:          str(it.Icon),
			MediaPlayerID: str(it.MediaPlayerID),
			Location:      client.Location{X: it.X.ValueInt64(), Y: it.Y.ValueInt64()},
			Size:          &client.ItemSize{Width: &w, Height: &h},
		}
		if s := str(it.SelectID); s != nil {
			api.Select = &client.ItemSelect{SelectID: *s}
		}
		if s := str(it.SensorID); s != nil {
			api.Sensor = &client.ItemSensor{SensorID: *s}
		}
		c, err := commandToAPI(it.Command)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i, err)
		}
		api.Command = c
		out = append(out, api)
	}
	return out, nil
}

func itemsToList(live []client.Item, prior []itemModel) (types.List, error) {
	elems := make([]attr.Value, 0, len(live))
	for i, it := range live {
		var pc *commandModel
		if i < len(prior) {
			pc = prior[i].Command
		}
		c, err := commandFromAPI(it.Command, pc)
		if err != nil {
			return types.ListNull(types.ObjectType{AttrTypes: itemAttrTypes}), fmt.Errorf("item %d: %w", i, err)
		}
		w, h := int64(1), int64(1)
		if it.Size != nil && it.Size.Width != nil {
			w = *it.Size.Width
		}
		if it.Size != nil && it.Size.Height != nil {
			h = *it.Size.Height
		}
		sel, sen := types.StringNull(), types.StringNull()
		if it.Select != nil {
			sel = types.StringValue(it.Select.SelectID)
		}
		if it.Sensor != nil {
			sen = types.StringValue(it.Sensor.SensorID)
		}
		elems = append(elems, types.ObjectValueMust(itemAttrTypes, map[string]attr.Value{
			"type":            types.StringValue(it.Type),
			"text":            strPtrValue(it.Text),
			"icon":            strPtrValue(it.Icon),
			"media_player_id": strPtrValue(it.MediaPlayerID),
			"select_id":       sel,
			"sensor_id":       sen,
			"x":               types.Int64Value(it.Location.X),
			"y":               types.Int64Value(it.Location.Y),
			"width":           types.Int64Value(w),
			"height":          types.Int64Value(h),
			"command":         commandObject(c),
		}))
	}
	return types.ListValueMust(types.ObjectType{AttrTypes: itemAttrTypes}, elems), nil
}

func (r *pageResource) body(ctx context.Context, plan pageModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	var items []itemModel
	diags.Append(plan.Items.ElementsAs(ctx, &items, false)...)
	api, err := itemsToAPI(items)
	if err != nil {
		diags.AddError("Invalid items", err.Error())
	}
	body := map[string]any{"items": api}
	switch {
	case plan.Name.IsNull():
		body["name"] = "" // Core clears the name with "" (null is ignored)
	case !plan.Name.IsUnknown():
		body["name"] = plan.Name.ValueString()
	}
	if !plan.GridWidth.IsUnknown() && !plan.GridHeight.IsUnknown() && !plan.GridWidth.IsNull() && !plan.GridHeight.IsNull() {
		body["grid"] = client.GridSize{Width: plan.GridWidth.ValueInt64(), Height: plan.GridHeight.ValueInt64()}
	} else if !plan.GridWidth.IsUnknown() || !plan.GridHeight.IsUnknown() {
		bothNull := plan.GridWidth.IsNull() && plan.GridHeight.IsNull()
		bothUnknown := plan.GridWidth.IsUnknown() && plan.GridHeight.IsUnknown()
		if !bothNull && !bothUnknown {
			diags.AddError("Incomplete grid", "Set both grid_width and grid_height, or neither.")
		}
	}
	return body, diags
}

func (r *pageResource) read(ctx context.Context, m *pageModel, diags *diag.Diagnostics) bool {
	p, err := r.data.client.GetPage(ctx, m.ActivityID.ValueString(), m.PageID.ValueString())
	if client.IsNotFound(err) {
		return false
	}
	if err != nil {
		diags.AddError("Cannot read page", err.Error())
		return false
	}
	var prior []itemModel
	if !m.Items.IsNull() && !m.Items.IsUnknown() {
		diags.Append(m.Items.ElementsAs(ctx, &prior, false)...)
	}
	m.ID = types.StringValue(m.ActivityID.ValueString() + "/" + p.PageID)
	m.PageID = types.StringValue(p.PageID)
	m.Name = nonEmptyString(p.Name)
	m.GridWidth = types.Int64Value(p.Grid.Width)
	m.GridHeight = types.Int64Value(p.Grid.Height)
	l, err := itemsToList(p.Items, prior)
	if err != nil {
		diags.AddError("Unsupported page item", err.Error())
		return false
	}
	m.Items = l
	return true
}

func (r *pageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body, d := r.body(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	act := plan.ActivityID.ValueString()
	unlock := r.data.client.Lock(act)
	defer unlock()
	if body["name"] == "" {
		delete(body, "name")
	}
	if _, ok := body["grid"]; !ok {
		body["grid"] = client.GridSize{Width: 4, Height: 6}
	}
	id, err := r.data.client.CreatePage(ctx, act, body)
	if err != nil {
		resp.Diagnostics.AddError("Cannot create page", err.Error())
		return
	}
	plan.PageID = types.StringValue(id)
	plan.ID = types.StringValue(act + "/" + id)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("activity_id"), plan.ActivityID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("page_id"), plan.PageID)...)
	if !r.read(ctx, &plan, &resp.Diagnostics) {
		resp.Diagnostics.AddError("Page vanished after create", "The remote did not return the created page "+id)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state pageModel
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

func (r *pageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var plan pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body, d := r.body(ctx, plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	act := plan.ActivityID.ValueString()
	unlock := r.data.client.Lock(act)
	defer unlock()
	// show_name / show_label / show_unit are not modelled; carry them over
	// from the live page so replacing items does not reset them.
	live, err := r.data.client.GetPage(ctx, act, plan.PageID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Cannot read page before update", err.Error())
		return
	}
	if items, ok := body["items"].([]client.Item); ok {
		preserveItemFlags(live.Items, items)
	}
	if err := r.data.client.UpdatePage(ctx, act, plan.PageID.ValueString(), body); err != nil {
		resp.Diagnostics.AddError("Cannot update page", err.Error())
		return
	}
	if !r.read(ctx, &plan, &resp.Diagnostics) {
		resp.Diagnostics.AddError("Page vanished after update", plan.ID.ValueString())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.data, &resp.Diagnostics) {
		return
	}
	var state pageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	act := state.ActivityID.ValueString()
	unlock := r.data.client.Lock(act)
	defer unlock()
	if err := r.data.client.DeletePage(ctx, act, state.PageID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Cannot delete page", err.Error())
	}
}

var _ = model.IsDefaultSize

// preserveItemFlags copies the unmodelled display flags of select and sensor
// items from live onto items, matched by entity ID.
func preserveItemFlags(live, items []client.Item) {
	sel := map[string]*client.ItemSelect{}
	sen := map[string]*client.ItemSensor{}
	for _, it := range live {
		if it.Select != nil {
			sel[it.Select.SelectID] = it.Select
		}
		if it.Sensor != nil {
			sen[it.Sensor.SensorID] = it.Sensor
		}
	}
	for i := range items {
		if s := items[i].Select; s != nil {
			if l, ok := sel[s.SelectID]; ok {
				s.ShowName = l.ShowName
			}
		}
		if s := items[i].Sensor; s != nil {
			if l, ok := sen[s.SensorID]; ok {
				s.ShowLabel, s.ShowUnit = l.ShowLabel, l.ShowUnit
			}
		}
	}
}
