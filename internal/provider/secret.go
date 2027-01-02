package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type secretResource struct{ client }

type secretModel struct {
	Path     types.String `tfsdk:"path"`
	Owner    types.String `tfsdk:"owner"`
	Mode     types.String `tfsdk:"mode"`
	Value    types.String `tfsdk:"value"`
	Rotation types.String `tfsdk:"rotation"`
	Version  types.String `tfsdk:"version"`
}

func (r *secretResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_secret"
}

func (r *secretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A file with a secret. Give the secret in value, such as a token, or leave value out: then the server generates 64 random hex digits, and a file that exists keeps its secret. A generated secret never leaves the server. A given one is not in the state, and not in a saved plan when it comes from an ephemeral variable.",
		Attributes: map[string]schema.Attribute{
			"path":  pathAttribute("Path of the file. Its folder must exist. Writing through a symbolic link is refused."),
			"owner": ownerAttribute(),
			"mode":  modeAttribute("0400"),
			"value": schema.StringAttribute{
				Optional: true, Sensitive: true, WriteOnly: true,
				Validators:  []validator.String{notEmpty{}},
				Description: "The secret, in place of a generated one. It replaces what the file has. Take it from an ephemeral variable: Terraform writes other variables, and text in the configuration, into a saved plan. Each plan sends it to the server over SSH, to see whether the file still has it. Without it again, the file keeps the last secret.",
			},
			"rotation": schema.StringAttribute{Optional: true, Description: "Any text, such as a date. Another text generates a new secret, and so does adding or removing it, also after an import. It does nothing with value."},
			"version":  versionAttribute("Changes whenever the file is written, also by hand. Use it to restart what reads the secret."),
		},
	}
}

// notEmpty does not repeat the value in its error, as matches does.
type notEmpty struct{}

func (notEmpty) Description(context.Context) string               { return "must not be empty" }
func (v notEmpty) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v notEmpty) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && req.ConfigValue.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}

// givenValue reads the configuration, because Terraform has a write-only value nowhere else.
func givenValue(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) types.String {
	var value types.String
	diags.Append(config.GetAttribute(ctx, path.Root("value"), &value)...)
	return value
}

func (r *secretResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || r.remote == nil {
		return
	}
	value := givenValue(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || value.IsNull() {
		return
	}
	same := false
	if !value.IsUnknown() {
		var file types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("path"), &file)...)
		// Every user of the server can see the arguments of a program, so the secret goes through the standard input.
		out, err := r.remote.run(ctx, value.ValueString(), `[ -f "$1" ] || exit 0
exec 3< "$1"
if [ -f /proc/self/fd/3 ] && [ "$(readlink /proc/self/fd/3)" = "$1" ] && cmp -s - /proc/self/fd/3; then echo same; fi`, file.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Could not compare "+file.ValueString(), err.Error())
			return
		}
		same = out == "same\n"
	}
	if !same {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("version"), types.StringUnknown())...)
	}
}

func (r *secretResource) apply(ctx context.Context, m *secretModel, value types.String, renew bool, diags *diag.Diagnostics) {
	what, stdin := "keep", ""
	if !value.IsNull() {
		what, stdin = "given", fmt.Sprintf("%d\n%s", len(value.ValueString()), value.ValueString())
	} else if renew {
		what = "renew"
	}
	_, err := r.remote.run(ctx, stdin, openNew+`[ ! -d "$1" ] || { echo "$1 is a folder" >&2; exit 1; }
if [ "$4" = given ]; then
  open_new "$1"
  read -r size
  cat >&3
  [ "$(wc -c < /proc/self/fd/3)" -eq "$size" ] || { echo "the connection ended before the whole secret arrived" >&2; exit 1; }
  if [ -f "$1" ] && ( exec 4< "$1"; [ -f /proc/self/fd/4 ] && [ "$(readlink /proc/self/fd/4)" = "$1" ] && cmp -s /proc/self/fd/3 /proc/self/fd/4 ); then
    rm -f "$new"
    new=
    exec 3< "$1"
    check_opened "$1"
  fi
elif [ ! -s "$1" ] || [ "$4" = renew ]; then
  open_new "$1"
  head -c 32 /dev/urandom | od -An -v -tx1 | tr -d ' \n' >&3
  [ "$(wc -c < /proc/self/fd/3)" -eq 64 ]
else
  exec 3< "$1"
  check_opened "$1"
fi
chown "$2" /proc/self/fd/3
chmod "$3" /proc/self/fd/3
[ -z "${new:-}" ] || mv -fT "$new" "$name"`, m.Path.ValueString(), m.Owner.ValueString(), m.Mode.ValueString(), what)
	var info pathInfo
	if err == nil {
		info, err = r.remote.stat(ctx, m.Path.ValueString())
	}
	if err != nil {
		diags.AddError("Could not write the secret "+m.Path.ValueString(), err.Error())
		return
	}
	m.Version = types.StringValue(info.version)
}

func (r *secretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m secretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	value := givenValue(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, value, false, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *secretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old secretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	value := givenValue(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, value, !m.Rotation.Equal(old.Rotation), &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *secretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m secretModel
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

func (r *secretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m secretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.remote.run(ctx, "", removeFile, m.Path.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not remove "+m.Path.ValueString(), err.Error())
	}
}

func (r *secretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("path"), req, resp)
}
