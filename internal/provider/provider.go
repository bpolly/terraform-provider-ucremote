// Package provider implements the ucremote Terraform provider.
package provider

import (
	"context"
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

	indexOnce sync.Once
	index     map[string]client.IncludedEntity
	indexErr  error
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
	if v, err := strconv.ParseBool(os.Getenv("UC_READ_ONLY")); err == nil {
		readOnly = v
	}
	if !cfg.ReadOnly.IsNull() && !cfg.ReadOnly.IsUnknown() {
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
	d.indexOnce.Do(func() {
		d.index = map[string]client.IncludedEntity{}
		acts, err := d.client.ListActivities(ctx)
		if err != nil {
			d.indexErr = err
			return
		}
		for _, s := range acts {
			a, err := d.client.GetActivity(ctx, s.EntityID)
			if err != nil {
				d.indexErr = err
				return
			}
			d.addIncluded(a.Options.IncludedEntities)
		}
		macros, err := d.client.ListMacros(ctx)
		if err != nil {
			d.indexErr = err
			return
		}
		for _, s := range macros {
			m, err := d.client.GetMacro(ctx, s.EntityID)
			if err != nil {
				d.indexErr = err
				return
			}
			d.addIncluded(m.Options.IncludedEntities)
		}
	})
	return d.index, d.indexErr
}

func (d *providerData) addIncluded(list []client.IncludedEntity) {
	for _, e := range list {
		if _, seen := d.index[e.EntityID]; !seen && e.EntityCommands != nil {
			d.index[e.EntityID] = e
		}
	}
}
