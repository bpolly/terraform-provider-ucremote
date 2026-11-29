package provider

import (
	"context"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

func listDefaultEmpty(attrs map[string]attr.Type) defaults.List {
	return listdefault.StaticValue(types.ListValueMust(types.ObjectType{AttrTypes: attrs}, []attr.Value{}))
}

type baseDS struct{ data *providerData }

func (b *baseDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	b.data = configureData(req.ProviderData, &resp.Diagnostics)
}

// ---- ucremote_version ----

// NewVersionDataSource returns ucremote_version.
func NewVersionDataSource() datasource.DataSource { return &versionDS{} }

type versionDS struct{ baseDS }

type versionModel struct {
	Model      types.String `tfsdk:"model"`
	DeviceName types.String `tfsdk:"device_name"`
	Hostname   types.String `tfsdk:"hostname"`
	API        types.String `tfsdk:"api"`
	Core       types.String `tfsdk:"core"`
	UI         types.String `tfsdk:"ui"`
	OS         types.String `tfsdk:"os"`
}

func (d *versionDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_version"
}

func (d *versionDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	s := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "Remote model and firmware versions (GET /pub/version).",
		Attributes: map[string]schema.Attribute{
			"model": s("Device model, e.g. `UCR3`."), "device_name": s("Device name."), "hostname": s("Hostname."),
			"api": s("Core-API version."), "core": s("Core service version."), "ui": s("UI version."), "os": s("OS version."),
		},
	}
}

func (d *versionDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.data, &resp.Diagnostics) {
		return
	}
	v, err := d.data.client.Version(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read version", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &versionModel{
		Model: types.StringValue(v.Model), DeviceName: types.StringValue(v.DeviceName), Hostname: types.StringValue(v.Hostname),
		API: types.StringValue(v.API), Core: types.StringValue(v.Core), UI: types.StringValue(v.UI), OS: types.StringValue(v.OS),
	})...)
}

// ---- ucremote_integrations ----

// NewIntegrationsDataSource returns ucremote_integrations.
func NewIntegrationsDataSource() datasource.DataSource { return &integrationsDS{} }

type integrationsDS struct{ baseDS }

var integrationAttrTypes = map[string]attr.Type{
	"integration_id": types.StringType,
	"driver_id":      types.StringType,
	"name":           types.MapType{ElemType: types.StringType},
	"enabled":        types.BoolType,
	"device_state":   types.StringType,
}

func (d *integrationsDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integrations"
}

func (d *integrationsDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Configured integration instances.",
		Attributes: map[string]schema.Attribute{
			"integrations": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"integration_id": schema.StringAttribute{Computed: true},
					"driver_id":      schema.StringAttribute{Computed: true},
					"name":           schema.MapAttribute{Computed: true, ElementType: types.StringType},
					"enabled":        schema.BoolAttribute{Computed: true},
					"device_state":   schema.StringAttribute{Computed: true, Description: "e.g. CONNECTED."},
				}},
			},
		},
	}
}

func (d *integrationsDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.data, &resp.Diagnostics) {
		return
	}
	list, err := d.data.client.ListIntegrations(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot list integrations", err.Error())
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].IntegrationID < list[j].IntegrationID })
	elems := make([]attr.Value, 0, len(list))
	for _, i := range list {
		elems = append(elems, types.ObjectValueMust(integrationAttrTypes, map[string]attr.Value{
			"integration_id": types.StringValue(i.IntegrationID),
			"driver_id":      types.StringValue(i.DriverID),
			"name":           langMap(i.Name),
			"enabled":        types.BoolValue(i.Enabled),
			"device_state":   types.StringValue(i.DeviceState),
		}))
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, pathRoot("integrations"),
		types.ListValueMust(types.ObjectType{AttrTypes: integrationAttrTypes}, elems))...)
}

// ---- entities ----

var entityAttrTypes = map[string]attr.Type{
	"entity_id":       types.StringType,
	"entity_type":     types.StringType,
	"integration_id":  types.StringType,
	"device_class":    types.StringType,
	"name":            types.MapType{ElemType: types.StringType},
	"features":        types.ListType{ElemType: types.StringType},
	"simple_commands": types.ListType{ElemType: types.StringType},
	"entity_commands": types.ListType{ElemType: types.StringType},
	"source_list":     types.ListType{ElemType: types.StringType},
	"has_source_list": types.BoolType,
}

func entityAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"entity_id":       schema.StringAttribute{Computed: true},
		"entity_type":     schema.StringAttribute{Computed: true, Description: "e.g. media_player, light, remote, macro."},
		"integration_id":  schema.StringAttribute{Computed: true},
		"device_class":    schema.StringAttribute{Computed: true},
		"name":            schema.MapAttribute{Computed: true, ElementType: types.StringType},
		"features":        schema.ListAttribute{Computed: true, ElementType: types.StringType},
		"simple_commands": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Driver simple commands (e.g. INPUT_GAME)."},
		"entity_commands": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Typed entity commands (e.g. media_player.on), from the remote's own metadata on activities/macros that include the entity. Empty when no activity or macro includes it yet."},
		"source_list":     schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "attributes.source_list, when published."},
		"has_source_list": schema.BoolAttribute{Computed: true, Description: "False when the driver publishes no source list (e.g. Onkyo); then any non-empty source string is accepted."},
	}
}

func strList(l []string) types.List {
	elems := make([]attr.Value, 0, len(l))
	for _, s := range l {
		elems = append(elems, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, elems)
}

func entityObject(e client.Entity, idx map[string]client.IncludedEntity) types.Object {
	src, has := e.SourceList()
	simple := e.SimpleCommands()
	var ec []string
	if x, ok := idx[e.EntityID]; ok {
		ec = x.EntityCommands
		if len(simple) == 0 {
			simple = x.SimpleCommands
		}
	}
	dc := types.StringNull()
	if e.DeviceClass != "" {
		dc = types.StringValue(e.DeviceClass)
	}
	return types.ObjectValueMust(entityAttrTypes, map[string]attr.Value{
		"entity_id":       types.StringValue(e.EntityID),
		"entity_type":     types.StringValue(e.EntityType),
		"integration_id":  types.StringValue(e.IntegrationID),
		"device_class":    dc,
		"name":            langMap(e.Name),
		"features":        strList(e.Features),
		"simple_commands": strList(simple),
		"entity_commands": strList(ec),
		"source_list":     strList(src),
		"has_source_list": types.BoolValue(has),
	})
}

// NewEntitiesDataSource returns ucremote_entities.
func NewEntitiesDataSource() datasource.DataSource { return &entitiesDS{} }

type entitiesDS struct{ baseDS }

type entitiesModel struct {
	EntityType    types.String `tfsdk:"entity_type"`
	IntegrationID types.String `tfsdk:"integration_id"`
	NameContains  types.String `tfsdk:"name_contains"`
	Entities      types.List   `tfsdk:"entities"`
	IDs           types.Map    `tfsdk:"ids"`
}

func (d *entitiesDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entities"
}

func (d *entitiesDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Configured entities with their supported commands and source lists.",
		Attributes: map[string]schema.Attribute{
			"entity_type":    schema.StringAttribute{Optional: true, Description: "Filter by entity type, e.g. `media_player`."},
			"integration_id": schema.StringAttribute{Optional: true, Description: "Filter by integration instance, e.g. `hass.main`."},
			"name_contains":  schema.StringAttribute{Optional: true, Description: "Case-insensitive substring filter on any localised name."},
			"entities": schema.ListNestedAttribute{
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: entityAttributes()},
			},
			"ids": schema.MapAttribute{Computed: true, ElementType: types.StringType, Description: "entity_id keyed by entity_id (convenience for `contains(keys(...))`)."},
		},
	}
}

func (d *entitiesDS) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.data, &resp.Diagnostics) {
		return
	}
	var m entitiesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	list, err := d.data.client.ListEntities(ctx, m.EntityType.ValueString(), m.IntegrationID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Cannot list entities", err.Error())
		return
	}
	idx, err := d.data.includedIndex(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read command metadata", err.Error())
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].EntityID < list[j].EntityID })
	needle := strings.ToLower(m.NameContains.ValueString())
	elems := []attr.Value{}
	ids := map[string]attr.Value{}
	for _, e := range list {
		if needle != "" && !nameMatches(e.Name, needle) {
			continue
		}
		elems = append(elems, entityObject(e, idx))
		ids[e.EntityID] = types.StringValue(e.EntityID)
	}
	m.Entities = types.ListValueMust(types.ObjectType{AttrTypes: entityAttrTypes}, elems)
	m.IDs = types.MapValueMust(types.StringType, ids)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func nameMatches(names map[string]string, needle string) bool {
	for _, n := range names {
		if strings.Contains(strings.ToLower(n), needle) {
			return true
		}
	}
	return false
}

// NewEntityDataSource returns ucremote_entity.
func NewEntityDataSource() datasource.DataSource { return &entityDS{} }

type entityDS struct{ baseDS }

func (d *entityDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity"
}

func (d *entityDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := entityAttributes()
	attrs["entity_id"] = schema.StringAttribute{Required: true, Description: "Entity ID to look up. Fails if it does not exist."}
	resp.Schema = schema.Schema{Description: "One configured entity with its supported commands and source list.", Attributes: attrs}
}

func (d *entityDS) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.data, &resp.Diagnostics) {
		return
	}
	var id types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, pathRoot("entity_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	e, err := d.data.client.GetEntity(ctx, id.ValueString())
	if client.IsNotFound(err) {
		resp.Diagnostics.AddError("Entity not found", "No entity "+id.ValueString()+" on the remote. It may have been re-keyed by a driver update (see uc-config diagnose).")
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read entity", err.Error())
		return
	}
	idx, err := d.data.includedIndex(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read command metadata", err.Error())
		return
	}
	obj := entityObject(*e, idx)
	var diags diag.Diagnostics
	for k, v := range obj.Attributes() {
		diags.Append(resp.State.SetAttribute(ctx, pathRoot(k), v)...)
	}
	resp.Diagnostics.Append(diags...)
}
