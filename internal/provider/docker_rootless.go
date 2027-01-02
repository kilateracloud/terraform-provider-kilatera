package provider

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

//go:embed scripts/docker_rootless.sh
var dockerRootlessScript string

//go:embed scripts/docker_rootless_destroy.sh
var dockerRootlessDestroyScript string

const dockerRootlessTimeout = 20 * time.Minute

type dockerRootlessResource struct{ client }

type dockerRootlessModel struct {
	User           types.String `tfsdk:"user"`
	MemoryMax      types.String `tfsdk:"memory_max"`
	MemorySwapMax  types.String `tfsdk:"memory_swap_max"`
	DisableRootful types.Bool   `tfsdk:"disable_rootful"`
	PurgeOnDestroy types.Bool   `tfsdk:"purge_on_destroy"`
	UID            types.Int64  `tfsdk:"uid"`
	DockerHost     types.String `tfsdk:"docker_host"`
	SubuidStart    types.Int64  `tfsdk:"subuid_start"`
	SubgidStart    types.Int64  `tfsdk:"subgid_start"`
	Running        types.Bool   `tfsdk:"running"`
}

func (r *dockerRootlessResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_runtime"
}

func limitAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Computed: true,
		Default:     stringdefault.StaticString("infinity"),
		Description: description + " Default infinity.",
		Validators:  []validator.String{matches(`^(infinity|[1-9][0-9]*[KMGT]?)$`, "a size such as 512M or 2G, or infinity")},
	}
}

func (r *dockerRootlessResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The place where containers run: rootless Docker on Ubuntu, for a user of its own without root rights. Installs Docker from Docker's own packages when it is missing. Needs root or sudo. Destroying it stops the daemon and its containers, but keeps the user, the packages and all data, unless purge_on_destroy is true.",
		Attributes: map[string]schema.Attribute{
			"user": schema.StringAttribute{
				Required:      true,
				Description:   "User that runs the daemon. Made when it does not exist, without a password or a login shell. One with rights as strong as root, such as sudo or the group docker, is refused.",
				Validators:    []validator.String{matches(`^[a-z_][a-z0-9_-]{0,31}$`, "a Linux user name")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"memory_max":      limitAttribute("Memory for the daemon and all its containers together, such as 2G."),
			"memory_swap_max": limitAttribute("Swap for the daemon and all its containers together, such as 512M."),
			"disable_rootful": schema.BoolAttribute{
				Optional: true, Computed: true,
				Default:     booldefault.StaticBool(false),
				Description: "Stops the root daemon that the server already had, and keeps it off. Refused while it has containers. A server without Docker never gets a root daemon. Default false.",
			},
			"purge_on_destroy": schema.BoolAttribute{
				Optional: true, Computed: true,
				Default:     booldefault.StaticBool(false),
				Description: "Makes a destroy, a replace or a change of user also delete the user with its home, and so every image, container and volume of its daemon. The plan warns before a destroy or a change of user, but not for -replace or taint. To move to another user safely, make it in a second resource first, because a change of user deletes the old one before it makes the new one. With the last such user, it also removes the Docker packages and settings, and /var/lib/docker and /var/lib/containerd with the images and data of the root daemon. Docker stays, without a message, when 0.1.0 installed it, or when any one of its packages, folders or settings was on the server before the first apply: one of the packages docker-ce, docker-ce-cli, containerd.io, docker-compose-plugin and docker-ce-rootless-extras, /var/lib/docker or /var/lib/containerd (even empty or mounted), /etc/docker/daemon.json, /etc/apt/sources.list.d/docker.sources, /etc/apt/keyrings/docker.asc, /etc/systemd/system/user@.service.d/delegate.conf or /etc/modules-load.d/docker-rootless.conf. A user that 0.2.0 or newer made with a new home still counts as a user after a destroy without purge, so Docker stays. Any other user counts only while it has the file .config/systemd/user/docker.service in its home. A destroy without purge removes that file, so such a user no longer counts: its data stays in its home, but the Docker packages can go. Refused for a user made by 0.1.0, by somebody else, or with a home that was there before. A home that does not exist counts as deleted, so mount its disk before a destroy. A destroy is also refused when the home is a link, has another owner or holds a mount. When Docker would go, it is refused too if the package docker.io or containerd of Ubuntu is installed, docker.service or containerd.service is enabled, /etc/docker/daemon.json or /var/lib/nerdctl exists, the root daemon has containers or volumes, a mount is below /var/lib/docker or /var/lib/containerd, a Docker package is on hold, or apt would remove or install another package. Helper packages such as uidmap, the group docker and the folder /etc/docker stay, and so do folders outside the home. A later user can get the user numbers that own them, so remove them or change their owner. Apply it before the destroy. Never set it for a server with data that you need. Default false.",
			},
			"uid": schema.Int64Attribute{
				Computed: true, Description: "Number of the user.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"docker_host": schema.StringAttribute{
				Computed: true, Description: "Address of the daemon on the server, for DOCKER_HOST.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"subuid_start": schema.Int64Attribute{
				Computed: true, Description: "First number of the user's range in /etc/subuid. User n of a container, from 1 up, is subuid_start + n - 1 on the server; root of a container is the user itself.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"subgid_start": schema.Int64Attribute{
				Computed: true, Description: "The same for groups, from /etc/subgid.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"running": schema.BoolAttribute{Computed: true, Description: "Whether the daemon answers and starts at boot. When it is false, the next apply repairs it."},
		},
	}
}

func (r *dockerRootlessResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var user types.String
	if !req.Plan.Raw.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("running"), true)...)
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("user"), &user)...)
	}
	if req.State.Raw.IsNull() {
		return
	}
	var state dockerRootlessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if state.PurgeOnDestroy.ValueBool() && !user.Equal(state.User) {
		resp.Diagnostics.AddWarning("This deletes the user "+state.User.ValueString()+" and all its data",
			"purge_on_destroy is true, so every image, container and volume of its Docker goes too. Nothing can bring them back.")
	}
}

func (r *dockerRootlessResource) apply(ctx context.Context, m *dockerRootlessModel, diags *diag.Diagnostics) {
	ctx, cancel := context.WithTimeout(ctx, dockerRootlessTimeout)
	defer cancel()
	user := m.User.ValueString()
	_, err := r.remote.run(ctx, "", dockerRootlessScript, user, m.MemoryMax.ValueString(), m.MemorySwapMax.ValueString(), strconv.FormatBool(m.DisableRootful.ValueBool()), strconv.FormatBool(m.PurgeOnDestroy.ValueBool()))
	if err == nil {
		err = r.read(ctx, m)
	}
	if err != nil {
		diags.AddError("Could not set up rootless Docker for "+user, err.Error())
	}
}

// read fills in what is on the server.
func (r *dockerRootlessResource) read(ctx context.Context, m *dockerRootlessModel) error {
	out, err := r.remote.run(ctx, "", `[ "$(id -u)" = 0 ] || { echo "This needs root: log in as root, or set sudo = true in the provider." >&2; exit 1; }
uid=$(id -u "$1" 2> /dev/null) || exit 44
home=$(getent passwd "$1" | cut -d: -f6)
running=false
if [ -e "/var/lib/systemd/linger/$1" ] && [ -e "$home/.config/systemd/user/default.target.wants/docker.service" ] &&
  timeout -k 5 20 runuser -u "$1" -- env -i HOME="$home" PATH=/usr/bin:/bin docker -H "unix:///run/user/$uid/docker.sock" info > /dev/null 2>&1; then running=true; fi
rootful=false
! systemctl is-active -q docker.service docker.socket || rootful=true
limit() { v=$(sed -n "s/^$1=//p" "/etc/systemd/system/user-$uid.slice.d/kilatera.conf" 2> /dev/null || true); echo "${v:-infinity}"; }
start() { v=$(grep -m 1 "^$2:" "$1" | cut -d: -f2); echo "${v:-0}"; }
echo "$uid" "$(start /etc/subuid "$1")" "$(start /etc/subgid "$1")" "$running" "$rootful" "$(limit MemoryMax)" "$(limit MemorySwapMax)"`, m.User.ValueString())
	if err != nil {
		return err
	}
	f := strings.Fields(out)
	if len(f) != 7 {
		return fmt.Errorf("unexpected answer: %q", out)
	}
	var numbers [3]int64
	for i := range numbers {
		if numbers[i], err = strconv.ParseInt(f[i], 10, 64); err != nil || numbers[i] == 0 {
			return fmt.Errorf("no user number, or no range in /etc/subuid or /etc/subgid: %q", out)
		}
	}
	uid := numbers[0]
	m.SubuidStart, m.SubgidStart = types.Int64Value(numbers[1]), types.Int64Value(numbers[2])
	m.UID, m.DockerHost = types.Int64Value(uid), types.StringValue(fmt.Sprintf("unix:///run/user/%d/docker.sock", uid))
	m.Running = types.BoolValue(f[3] == "true")
	// False means "leave it alone", so only a true can be out of date.
	m.DisableRootful = types.BoolValue(m.DisableRootful.ValueBool() && f[4] == "false")
	m.PurgeOnDestroy = types.BoolValue(m.PurgeOnDestroy.ValueBool())
	m.MemoryMax, m.MemorySwapMax = types.StringValue(f[5]), types.StringValue(f[6])
	return nil
}

func (r *dockerRootlessResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m dockerRootlessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *dockerRootlessResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m dockerRootlessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *dockerRootlessResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m dockerRootlessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read rootless Docker of "+m.User.ValueString(), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *dockerRootlessResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m dockerRootlessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, dockerRootlessTimeout)
	defer cancel()
	_, err := r.remote.run(ctx, "", dockerRootlessDestroyScript, m.User.ValueString(), strconv.FormatBool(m.PurgeOnDestroy.ValueBool()))
	if err != nil {
		resp.Diagnostics.AddError("Could not remove rootless Docker of "+m.User.ValueString(), err.Error())
	}
}

func (r *dockerRootlessResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("user"), req, resp)
}
