package provider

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
)

// useDaemon is for scripts that get docker_host as $2. Empty leaves the choice to the docker command.
const useDaemon = `[ -z "$2" ] || export DOCKER_HOST="$2"
`

type composeResource struct{ client }

type composeModel struct {
	Directory   types.String `tfsdk:"directory"`
	Content     types.String `tfsdk:"content"`
	DockerHost  types.String `tfsdk:"docker_host"`
	WaitSeconds types.Int64  `tfsdk:"wait_seconds"`
	Running     types.Bool   `tfsdk:"running"`
}

func (r *composeResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_compose_stack"
}

func (r *composeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Docker Compose stack, run by the docker compose command of the server. Destroying it removes the containers and networks, never a volume or a folder.",
		Attributes: map[string]schema.Attribute{
			"directory": pathAttribute("Folder for compose.yml. It must exist."),
			"content":   schema.StringAttribute{Required: true, Description: "Compose file, with a name at the top. It is in the state, so refer to files for secrets. Put the version of a mounted file in a label, so a new version replaces the container."},
			"docker_host": schema.StringAttribute{
				Optional:      true,
				Description:   "Socket of the daemon on the server, such as the docker_host of kilatera_docker_rootless. Another one replaces the stack, and volumes stay behind. Default is the daemon that the docker command of the login uses.",
				Validators:    []validator.String{matches(`^unix://(/[A-Za-z0-9_.-]+)+$`, "a socket, such as unix:///run/user/1000/docker.sock")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"wait_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(300), Description: "How long to wait until every container is running and healthy. Default 300."},
			"running":      schema.BoolAttribute{Computed: true, Description: "Whether every service runs and none is unhealthy. When it is false, the next apply starts the stack."},
		},
	}
}

// A stack that stopped shows up in the plan, and the apply starts it.
func (r *composeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var m composeModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.Running = types.BoolValue(true)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, m)...)
}

func (r *composeResource) apply(ctx context.Context, m composeModel, diags *diag.Diagnostics) {
	wait := m.WaitSeconds.ValueInt64()
	// The pull comes on top of the wait.
	ctx, cancel := context.WithTimeout(ctx, time.Duration(wait)*time.Second+20*time.Minute)
	defer cancel()
	_, err := r.remote.run(ctx, m.Content.ValueString(), useDaemon+`cd "$1"
umask 022
new=.compose.new.yml
trap 'rm -f "$new"' EXIT
cat > "$new"
docker compose -f "$new" config --quiet
mv -f "$new" compose.yml
docker compose --progress quiet up --detach --remove-orphans --quiet-pull --wait --wait-timeout "$3" < /dev/null ||
  { docker compose ps --all >&2; docker compose logs --no-color --tail 15 >&2; exit 1; }`,
		m.Directory.ValueString(), m.DockerHost.ValueString(), fmt.Sprint(wait))
	if err != nil {
		diags.AddError("Could not start the stack in "+m.Directory.ValueString(), err.Error())
	}
}

// read fills in what is on the server.
func (r *composeResource) read(ctx context.Context, m *composeModel) error {
	dir := m.Directory.ValueString()
	content, err := r.remote.run(ctx, "", `[ -f "$1/compose.yml" ] || exit 44; cat "$1/compose.yml"`, dir)
	if err != nil {
		return err
	}
	// Without its daemon nothing runs, and the resource that makes the daemon has to get its turn.
	bad, err := r.remote.run(ctx, "", useDaemon+`cd "$1"
if [ -n "$2" ] && ! docker info > /dev/null 2>&1; then echo daemon; exit; fi
services=$(docker compose config --services)
states=$(docker compose ps --all --format '{{.Service}} {{.State}}/{{.Health}}')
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
func (r *composeResource) save(ctx context.Context, m *composeModel, diags *diag.Diagnostics) (exists bool) {
	r.apply(ctx, *m, diags)
	if !diags.HasError() {
		m.Running = types.BoolValue(true)
		return true
	}
	err := r.read(ctx, m)
	if errors.Is(err, errMissing) {
		return false
	}
	m.Running = types.BoolValue(err == nil && m.Running.ValueBool())
	return true
}

func (r *composeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m composeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.save(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *composeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m composeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.save(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *composeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m composeModel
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
		resp.Diagnostics.AddError("Could not read the stack in "+m.Directory.ValueString(), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *composeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m composeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.remote.run(ctx, "", useDaemon+`[ -f "$1/compose.yml" ] || exit 0
cd "$1"
docker compose --progress quiet down --remove-orphans
rm -f compose.yml`, m.Directory.ValueString(), m.DockerHost.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not remove the stack in "+m.Directory.ValueString(), err.Error())
	}
}
