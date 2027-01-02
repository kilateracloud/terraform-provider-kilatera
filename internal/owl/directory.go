package owl

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

type directoryResource struct{ client }

type directoryModel struct {
	Path  types.String `tfsdk:"path"`
	Owner types.String `tfsdk:"owner"`
	Mode  types.String `tfsdk:"mode"`
}

func (r *directoryResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_directory"
}

func (r *directoryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A folder. Takes over one that exists. Destroying it removes the folder only when it is empty, so data is never deleted.",
		Attributes: map[string]schema.Attribute{
			"path":  pathAttribute("Path of the folder. Parents that do not exist are made too. Writing through a symbolic link is refused."),
			"owner": ownerAttribute(),
			"mode":  modeAttribute("0755"),
		},
	}
}

func (r *directoryResource) apply(ctx context.Context, m directoryModel, diags *diag.Diagnostics) {
	_, err := r.remote.Run(ctx, "", ssh.InParent+`there=$1
while [ ! -d "$there" ]; do there=$(dirname "$there"); done
cd "$there"
[ "$(pwd -P)" = "$there" ] || refuse_link "$1"
mkdir -p "$1"
cd "$1"
[ "$(pwd -P)" = "$1" ] || refuse_link "$1"
chown "$2" .
chmod "$3" .`,
		m.Path.ValueString(), m.Owner.ValueString(), m.Mode.ValueString())
	if err != nil {
		diags.AddError("Could not make the folder "+m.Path.ValueString(), err.Error())
	}
}

func (r *directoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m directoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *directoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m directoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *directoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m directoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	info, err := r.remote.Stat(ctx, m.Path.ValueString())
	if errors.Is(err, ssh.ErrMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err == nil && info.Kind != "directory" {
		err = errors.New("it is not a folder")
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the folder "+m.Path.ValueString(), err.Error())
		return
	}
	m.Owner, m.Mode = types.StringValue(info.Owner), types.StringValue(info.Mode)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *directoryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m directoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.remote.Run(ctx, "", ssh.InParent+`[ -d "$1" ] || exit 0
enter_parent "$1"
if [ -n "$(ls -A "$name")" ]; then echo kept; else rmdir "$name"; fi`, m.Path.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not remove the folder "+m.Path.ValueString(), err.Error())
	} else if out != "" {
		resp.Diagnostics.AddWarning("Kept the folder "+m.Path.ValueString(), "It is not empty. Remove it on the server if its contents may go.")
	}
}

func (r *directoryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("path"), req, resp)
}
