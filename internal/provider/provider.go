package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type kilateraProvider struct{ version string }

type providerModel struct {
	Host    types.String `tfsdk:"host"`
	Sudo    types.Bool   `tfsdk:"sudo"`
	Command types.List   `tfsdk:"command"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &kilateraProvider{version} }
}

func (p *kilateraProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName, resp.Version = "kilatera", p.version
}

func (p *kilateraProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages folders, files, passwords, certificates, containers, Docker Compose stacks and rootless Docker on your own Linux server, over the ssh command of this computer. These resources are OWL, the Owner-managed Workload Layer.",
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Optional:    true,
				Description: "Server as the ssh command knows it: a Host alias of ~/.ssh/config, or user@address.",
				Validators:  []validator.String{matches(`^[A-Za-z0-9_][A-Za-z0-9_.@:-]*$`, "a host alias or user@address")},
			},
			"sudo": schema.BoolAttribute{
				Optional:    true,
				Description: "Runs everything with sudo, which must not ask for a password. Needed when the login is not root.",
			},
			"command": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "Command that runs a program on the server, in place of ssh and host, such as [\"docker\", \"exec\", \"-i\", \"<container>\"] in a test.",
			},
		},
	}
}

func (p *kilateraProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.Host.IsUnknown() || m.Command.IsUnknown() {
		missing := noServer{"The server is not known yet", "A resource on a server needs host or command of the provider at plan time."}
		resp.ResourceData, resp.DataSourceData = missing, missing
		return
	}
	var command []string
	resp.Diagnostics.Append(m.Command.ElementsAs(ctx, &command, true)...)
	if m.Host.ValueString() != "" && len(command) != 0 {
		resp.Diagnostics.AddError("Set host or command", "The provider takes only one of the two.")
		return
	}
	if m.Host.ValueString() == "" && len(command) == 0 {
		missing := noServer{"Set host or command", "A resource on a server needs one of the two in the provider."}
		resp.ResourceData, resp.DataSourceData = missing, missing
		return
	}
	r := newRemote(m.Host.ValueString(), command, m.Sudo.ValueBool())
	resp.ResourceData, resp.DataSourceData = r, r
}

func (p *kilateraProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &directoryResource{} },
		func() resource.Resource { return &fileResource{} },
		func() resource.Resource { return &passwordResource{} },
		func() resource.Resource { return &certificateResource{} },
		func() resource.Resource { return &composeResource{} },
		func() resource.Resource { return &containerResource{} },
		func() resource.Resource { return &dockerRootlessResource{} },
	}
}

func (p *kilateraProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return &pathDataSource{} }}
}

// noServer is the error of each resource that works on a server.
type noServer struct{ summary, detail string }

// client holds the connection; every resource embeds it.
type client struct{ remote *remote }

func (c *client) connect(data any, diags *diag.Diagnostics) {
	if data == nil {
		return
	}
	if missing, ok := data.(noServer); ok {
		diags.AddError(missing.summary, missing.detail)
		return
	}
	r, ok := data.(*remote)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("%T", data))
		return
	}
	c.remote = r
}

func (c *client) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c.connect(req.ProviderData, &resp.Diagnostics)
}
