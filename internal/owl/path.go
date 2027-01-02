package owl

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

type pathDataSource struct{ client }

type pathModel struct {
	Path    types.String `tfsdk:"path"`
	Exists  types.Bool   `tfsdk:"exists"`
	Owner   types.String `tfsdk:"owner"`
	Mode    types.String `tfsdk:"mode"`
	Version types.String `tfsdk:"version"`
}

func (d *pathDataSource) Metadata(_ context.Context, _ datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_path"
}

func (d *pathDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks at a file or folder that was put on the server by hand, such as a file with keys. Never reads what is in it.",
		Attributes: map[string]schema.Attribute{
			"path":    schema.StringAttribute{Required: true, Validators: []validator.String{isPath}, Description: "Path to look at."},
			"exists":  schema.BoolAttribute{Computed: true, Description: "Whether something is there. The other values are null when it is not."},
			"owner":   schema.StringAttribute{Computed: true, Description: "Owner as uid:gid."},
			"mode":    schema.StringAttribute{Computed: true, Description: "Permissions in four octal digits."},
			"version": schema.StringAttribute{Computed: true, Description: "Changes whenever it is written."},
		},
	}
}

func (d *pathDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.connect(req.ProviderData, &resp.Diagnostics)
}

func (d *pathDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m pathModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	info, err := d.remote.Stat(ctx, m.Path.ValueString())
	switch {
	case errors.Is(err, ssh.ErrMissing):
		m.Exists = types.BoolValue(false)
	case err != nil:
		resp.Diagnostics.AddError("Could not look at "+m.Path.ValueString(), err.Error())
		return
	default:
		m.Exists = types.BoolValue(true)
		m.Owner, m.Mode, m.Version = types.StringValue(info.Owner), types.StringValue(info.Mode), types.StringValue(info.Version)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
