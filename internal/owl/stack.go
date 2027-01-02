package owl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
	"github.com/kilateracloud/terraform-provider-kilatera/internal/utils"
)

// The user of a rootless daemon can replace its socket, so root never talks to it directly.
const onDaemon = `uid=$(echo "$2" | sed -n -E 's|^unix://(/var)?/run/user/([0-9]+)/.*|\2|p')
[ "$(id -u)" = 0 ] || uid=
user=$(getent passwd "$uid" | cut -d: -f1)
home=$(getent passwd "$uid" | cut -d: -f6)
user_is_gone() { [ -n "$uid" ] && [ -z "$user" ]; }
on_daemon() {
  seconds=$1
  shift
  if [ -n "$uid" ]; then
    set -- runuser -u "$user" -- env -i HOME="$home" PATH=/usr/sbin:/usr/bin:/sbin:/bin DOCKER_HOST="$docker_host" "$@"
  elif [ -n "$docker_host" ]; then
    set -- env DOCKER_HOST="$docker_host" "$@"
  fi
  code=0
  timeout -k 5 "$seconds" "$@" || code=$?
  [ "$code" != 124 ] || echo "Docker did not answer within $seconds seconds." >&2
  return "$code"
}
docker_host=$2
only_root_can_write() {
  [ "$(pwd -P)" = "$1" ] || return 1
  folder=$1
  while [ -z "$(find "$folder" -maxdepth 0 \( ! -uid 0 -o -perm /022 \))" ]; do
    [ "$folder" != / ] || return 0
    folder=$(dirname "$folder")
  done
  return 1
}
`

type stackResource struct{ client }

type stackModel struct {
	Directory   types.String `tfsdk:"directory"`
	Content     types.String `tfsdk:"content"`
	DockerHost  types.String `tfsdk:"docker_host"`
	WaitSeconds types.Int64  `tfsdk:"wait_seconds"`
	Running     types.Bool   `tfsdk:"running"`
}

func (r *stackResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_stack"
}

func (r *stackResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Docker Compose stack, run by the docker compose command of the server. Destroying it removes the containers and networks, never a volume or a folder.",
		Attributes: map[string]schema.Attribute{
			"directory": pathAttribute("Folder for compose.yml. It must exist."),
			"content":   schema.StringAttribute{Required: true, Description: "Compose file, with a name at the top. It is in the state, so refer to files for secrets. Put the version of a mounted file in a label, so a new version replaces the container."},
			"docker_host": schema.StringAttribute{
				Optional:      true,
				Description:   "Socket of the daemon on the server, such as the docker_host of kilatera_owl_runtime. Another one replaces the stack, and volumes stay behind. For a socket in /run/user, docker runs as that user: the folder and those above it must belong to root, without a symbolic link in the path, and registry logins and an env_file are those the user can read. Default is the daemon that the docker command of the login uses.",
				Validators:    []validator.String{utils.Matches(`^unix://(/[A-Za-z0-9_.-]+)+$`, "a socket, such as unix:///run/user/1000/docker.sock")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"wait_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(300), Description: "How long to wait until every container is running and healthy. Default 300."},
			"running":      schema.BoolAttribute{Computed: true, Description: "Whether every service runs and none is unhealthy. When it is false, the next apply starts the stack."},
		},
	}
}

// A stack that stopped shows up in the plan, and the apply starts it.
func (r *stackResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var m stackModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.Running = types.BoolValue(true)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, m)...)
}

func (r *stackResource) apply(ctx context.Context, m stackModel, diags *diag.Diagnostics) {
	wait := m.WaitSeconds.ValueInt64()
	// The pull comes on top of the wait.
	ctx, cancel := context.WithTimeout(ctx, time.Duration(wait)*time.Second+20*time.Minute)
	defer cancel()
	_, err := r.remote.Run(ctx, ssh.Sized(m.Content.ValueString()), onDaemon+ssh.Receive+`cd "$1"
if [ -n "$uid" ] && ! only_root_can_write "$1"; then
  echo "For a rootless daemon, $1 and the folders above it must belong to root, without write access for others or a symbolic link in the path." >&2
  exit 1
fi
if user_is_gone; then echo "There is no user $uid for $2." >&2; exit 1; fi
umask 022
new=.compose.new.yml
rm -f "$new"
trap 'rm -f "$new"' EXIT
receive 3> "$new"
on_daemon 60 docker compose -f "$new" config --quiet
mv -fT "$new" compose.yml
on_daemon "$4" docker compose --progress quiet up --detach --remove-orphans --quiet-pull --wait --wait-timeout "$3" < /dev/null ||
  { on_daemon 60 docker compose ps --all >&2; on_daemon 60 docker compose logs --no-color --tail 15 >&2; exit 1; }`,
		m.Directory.ValueString(), m.DockerHost.ValueString(), fmt.Sprint(wait), fmt.Sprint(wait+20*60))
	if err != nil {
		diags.AddError("Could not start the stack in "+m.Directory.ValueString(), err.Error())
	}
}

// read fills in what is on the server.
func (r *stackResource) read(ctx context.Context, m *stackModel) error {
	dir := m.Directory.ValueString()
	// What another user may have put there counts as empty, so the plan replaces it.
	content, err := r.remote.Run(ctx, "", onDaemon+`[ -e "$1/compose.yml" ] || [ -h "$1/compose.yml" ] || exit 44
cd "$1"
if [ -n "$uid" ] && { [ -h compose.yml ] || ! only_root_can_write "$1"; }; then exit; fi
cat compose.yml`, dir, m.DockerHost.ValueString())
	if err != nil {
		return err
	}
	if content == "" {
		m.Content, m.Running = types.StringValue(""), types.BoolValue(false)
		return nil
	}
	// Without its daemon nothing runs, and the resource that makes the daemon has to get its turn.
	bad, err := r.remote.Run(ctx, "", onDaemon+`cd "$1"
if [ -n "$2" ] && ! on_daemon 20 docker info > /dev/null 2>&1; then echo daemon; exit; fi
services=$(on_daemon 60 docker compose config --services)
states=$(on_daemon 60 docker compose ps --all --format '{{.Service}} {{.State}}/{{.Health}}')
for service in $services; do
  echo "$states" | grep -q "^$service " || echo "$service"
done
echo "$states" | grep -Ev ' running/(healthy|starting)?$' || true`, dir, m.DockerHost.ValueString())
	if err != nil {
		return err
	}
	m.Content, m.Running = types.StringValue(content), types.BoolValue(strings.TrimSpace(bad) == "")
	return nil
}

// save applies the plan. After a failure the state gets what is on the server, not what was planned.
func (r *stackResource) save(ctx context.Context, m *stackModel, diags *diag.Diagnostics) (exists bool) {
	r.apply(ctx, *m, diags)
	if !diags.HasError() {
		m.Running = types.BoolValue(true)
		return true
	}
	err := r.read(ctx, m)
	if errors.Is(err, ssh.ErrMissing) {
		return false
	}
	m.Running = types.BoolValue(err == nil && m.Running.ValueBool())
	return true
}

func (r *stackResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m stackModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.save(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *stackResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m stackModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.save(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *stackResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m stackModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, ssh.ErrMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the stack in "+m.Directory.ValueString(), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *stackResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m stackModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.remote.Run(ctx, "", onDaemon+`[ -f "$1/compose.yml" ] || exit 0
cd "$1"
if ! user_is_gone; then on_daemon 600 docker compose --progress quiet down --remove-orphans; fi
rm -f compose.yml`, m.Directory.ValueString(), m.DockerHost.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not remove the stack in "+m.Directory.ValueString(), err.Error())
	}
}
