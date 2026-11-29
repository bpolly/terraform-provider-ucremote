// Package provider implements the ucremote Terraform provider.
package provider

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

var _ provider.Provider = (*ucProvider)(nil)

type ucProvider struct {
	version string
}

// New returns a provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &ucProvider{version: version} }
}

type providerModel struct {
	Host     types.String `tfsdk:"host"`
	APIKey   types.String `tfsdk:"api_key"`
	ReadOnly types.Bool   `tfsdk:"read_only"`
}

// providerData is shared by all resources and data sources of one provider
// instance.
type providerData struct {
	client *client.Client

	indexMu sync.Mutex
	index   map[string]client.IncludedEntity // nil until built successfully
}

func (p *ucProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "ucremote"
	resp.Version = p.version
}

func (p *ucProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage activities, macros, button mappings and activity pages of an Unfolded Circle Remote 3 (or Remote Two) through its local REST Core-API.",
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Optional:    true,
				Description: "Remote address, e.g. `http://192.0.2.10` or `http://remote.local/api`. Defaults to the `UC_HOST` environment variable.",
			},
			"api_key": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Core-API key (Bearer token). Defaults to the `UC_API_KEY` environment variable.",
			},
			"read_only": schema.BoolAttribute{
				Optional:    true,
				Description: "Refuse every write request (POST/PUT/PATCH/DELETE) at the HTTP layer. Plans, imports and refreshes still work. Defaults to the `UC_READ_ONLY` environment variable, else false.",
			},
		},
	}
}

func (p *ucProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.Host.IsUnknown() || cfg.APIKey.IsUnknown() {
		// Defer: resources will report a clear error if used before known.
		return
	}
	host := os.Getenv("UC_HOST")
	if !cfg.Host.IsNull() {
		host = cfg.Host.ValueString()
	}
	key := os.Getenv("UC_API_KEY")
	if !cfg.APIKey.IsNull() {
		key = cfg.APIKey.ValueString()
	}
	readOnly := false
	if env := os.Getenv("UC_READ_ONLY"); env != "" {
		v, err := strconv.ParseBool(env)
		if err != nil {
			// Fail closed: a typo must never silently enable writes.
			resp.Diagnostics.AddAttributeError(path.Root("read_only"), "Invalid UC_READ_ONLY",
				fmt.Sprintf("UC_READ_ONLY=%q is not a boolean; use true or false.", env))
			return
		}
		readOnly = v
	}
	switch {
	case cfg.ReadOnly.IsUnknown():
		readOnly = true // not known until apply: refuse writes rather than guess
	case !cfg.ReadOnly.IsNull():
		readOnly = cfg.ReadOnly.ValueBool()
	}
	if host == "" {
		resp.Diagnostics.AddAttributeError(path.Root("host"), "Missing remote host", "Set host in the provider block or the UC_HOST environment variable.")
		return
	}
	if key == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing API key", "Set api_key in the provider block or the UC_API_KEY environment variable.")
		return
	}
	c, err := client.New(client.Config{Host: host, APIKey: key, ReadOnly: readOnly})
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	data := &providerData{client: c}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *ucProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewActivityResource,
		NewMacroResource,
		NewActivityButtonResource,
		NewActivityPageResource,
	}
}

func (p *ucProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewVersionDataSource,
		NewIntegrationsDataSource,
		NewEntitiesDataSource,
		NewEntityDataSource,
	}
}

// includedIndex maps entity ID -> included_entities metadata gathered from
// every activity and macro. /entities/{id} omits entity_commands; this is the
// remote's own command metadata for entities already used elsewhere.
func (d *providerData) includedIndex(ctx context.Context) (map[string]client.IncludedEntity, error) {
	d.indexMu.Lock()
	defer d.indexMu.Unlock()
	if d.index != nil {
		return d.index, nil
	}
	// Built into a local map and cached only on success, so a transient
	// failure is retried by the next caller.
	index := map[string]client.IncludedEntity{}
	acts, err := d.client.ListActivities(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range acts {
		a, err := d.client.GetActivity(ctx, s.EntityID)
		if err != nil {
			return nil, err
		}
		addIncluded(index, a.Options.IncludedEntities)
	}
	macros, err := d.client.ListMacros(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range macros {
		m, err := d.client.GetMacro(ctx, s.EntityID)
		if err != nil {
			return nil, err
		}
		addIncluded(index, m.Options.IncludedEntities)
	}
	d.index = index
	return index, nil
}

func addIncluded(index map[string]client.IncludedEntity, list []client.IncludedEntity) {
	for _, e := range list {
		if _, seen := index[e.EntityID]; !seen && e.EntityCommands != nil {
			index[e.EntityID] = e
		}
	}
}
