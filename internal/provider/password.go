package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type passwordResource struct{ client }

type passwordModel struct {
	Path     types.String `tfsdk:"path"`
	Owner    types.String `tfsdk:"owner"`
	Mode     types.String `tfsdk:"mode"`
	Rotation types.String `tfsdk:"rotation"`
	Version  types.String `tfsdk:"version"`
}

func (r *passwordResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_linux_password"
}

func (r *passwordResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A file with a random password of 64 hex digits, made on the server. The password never leaves it, so it is not in the plan, the state or a log. Keeps the password of a file that exists.",
		Attributes: map[string]schema.Attribute{
			"path":     pathAttribute("Path of the file. Its folder must exist. Writing through a symbolic link is refused."),
			"owner":    ownerAttribute(),
			"mode":     modeAttribute("0400"),
			"rotation": schema.StringAttribute{Optional: true, Description: "Any text, such as a date. Another text makes a new password."},
			"version":  versionAttribute("Changes whenever the file is written, also by hand. Use it to restart what reads the password."),
		},
	}
}

func (r *passwordResource) apply(ctx context.Context, m *passwordModel, renew bool, diags *diag.Diagnostics) {
	keep := "keep"
	if renew {
		keep = "renew"
	}
	_, err := r.remote.run(ctx, "", openNew+`if [ ! -s "$1" ] || [ "$4" = renew ]; then
  open_new "$1"
  head -c 32 /dev/urandom | od -An -v -tx1 | tr -d ' \n' >&3
  [ "$(wc -c < /proc/self/fd/3)" -eq 64 ]
else
  exec 3< "$1"
  check_opened "$1"
fi
chown "$2" /proc/self/fd/3
chmod "$3" /proc/self/fd/3
[ -z "${new:-}" ] || mv -fT "$new" "$name"`, m.Path.ValueString(), m.Owner.ValueString(), m.Mode.ValueString(), keep)
	var info pathInfo
	if err == nil {
		info, err = r.remote.stat(ctx, m.Path.ValueString())
	}
	if err != nil {
		diags.AddError("Could not make the password "+m.Path.ValueString(), err.Error())
		return
	}
	m.Version = types.StringValue(info.version)
}

func (r *passwordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m passwordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, false, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *passwordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old passwordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, !m.Rotation.Equal(old.Rotation), &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *passwordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m passwordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	info, err := r.remote.stat(ctx, m.Path.ValueString())
	if errors.Is(err, errMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err == nil && info.kind != "file" {
		err = errors.New("it is not a file")
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read "+m.Path.ValueString(), err.Error())
		return
	}
	m.Owner, m.Mode, m.Version = types.StringValue(info.owner), types.StringValue(info.mode), types.StringValue(info.version)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *passwordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m passwordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.remote.run(ctx, "", removeFile, m.Path.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not remove "+m.Path.ValueString(), err.Error())
	}
}

func (r *passwordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("path"), req, resp)
}
