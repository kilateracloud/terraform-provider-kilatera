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

type fileResource struct{ client }

type fileModel struct {
	Path    types.String `tfsdk:"path"`
	Content types.String `tfsdk:"content"`
	Owner   types.String `tfsdk:"owner"`
	Mode    types.String `tfsdk:"mode"`
}

func (r *fileResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_file"
}

func (r *fileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A text file. Its content is in the state, so never put a secret in it; use kilatera_owl_secret.",
		Attributes: map[string]schema.Attribute{
			"path":    pathAttribute("Path of the file. Its folder must exist. Writing through a symbolic link is refused."),
			"content": schema.StringAttribute{Required: true, Description: "Text of the file."},
			"owner":   ownerAttribute(),
			"mode":    modeAttribute("0644"),
		},
	}
}

func (r *fileResource) apply(ctx context.Context, m fileModel, diags *diag.Diagnostics) {
	err := r.remote.WriteFile(ctx, m.Path.ValueString(), m.Content.ValueString(), m.Owner.ValueString(), m.Mode.ValueString())
	if err != nil {
		diags.AddError("Could not write "+m.Path.ValueString(), err.Error())
	}
}

func (r *fileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m fileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *fileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m fileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *fileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m fileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	info, err := r.remote.Stat(ctx, m.Path.ValueString())
	if errors.Is(err, ssh.ErrMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	var content string
	if err == nil && info.Kind != "file" {
		err = errors.New("it is not a file")
	}
	if err == nil {
		// Behind a link counts as empty, so no other file ends up in the state.
		content, err = r.remote.Run(ctx, "", `exec 3< "$1"
[ "$(readlink /proc/self/fd/3)" != "$1" ] || cat <&3`, m.Path.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read "+m.Path.ValueString(), err.Error())
		return
	}
	m.Content, m.Owner, m.Mode = types.StringValue(content), types.StringValue(info.Owner), types.StringValue(info.Mode)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *fileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m fileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.remote.Run(ctx, "", ssh.RemoveFile, m.Path.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not remove "+m.Path.ValueString(), err.Error())
	}
}

func (r *fileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("path"), req, resp)
}
