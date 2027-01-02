package owl

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
	"github.com/kilateracloud/terraform-provider-kilatera/internal/utils"
)

//go:embed scripts/container.sh
var containerScript string

const (
	containerRestart     = "unless-stopped"
	containerWaitSeconds = 300
	containerStaged      = "/var/lib/kilatera/containers/%s/staged/%d"
	// A file with this in the state is one that Terraform did not write, or may not read.
	notOurText = "(Terraform did not make this file. The next apply removes it.)"
	// A command that somebody else gave can have a password or token in it.
	notOurCommand = "(Terraform did not make this command. The next apply sets the one of the configuration.)"
)

type containerResource struct{ client }

type containerModel struct {
	Name        types.String  `tfsdk:"name"`
	Image       types.String  `tfsdk:"image"`
	Command     types.List    `tfsdk:"command"`
	Networks    types.Map     `tfsdk:"networks"`
	Mounts      types.Map     `tfsdk:"mounts"`
	Config      types.Map     `tfsdk:"config"`
	Check       types.List    `tfsdk:"check"`
	Reload      types.List    `tfsdk:"reload"`
	Healthcheck types.Object  `tfsdk:"healthcheck"`
	Restart     types.String  `tfsdk:"restart"`
	ReadOnly    types.Bool    `tfsdk:"read_only"`
	CapDrop     types.Set     `tfsdk:"cap_drop"`
	MemoryMB    types.Int64   `tfsdk:"memory_mb"`
	CPUs        types.Float64 `tfsdk:"cpus"`
	PidsLimit   types.Int64   `tfsdk:"pids_limit"`
	StartFirst  types.Bool    `tfsdk:"start_first"`
	WaitSeconds types.Int64   `tfsdk:"wait_seconds"`
	Running     types.Bool    `tfsdk:"running"`
	Unmanaged   types.List    `tfsdk:"unmanaged"`
}

type containerNetworkModel struct {
	Aliases types.Set `tfsdk:"aliases"`
}

type containerMountModel struct {
	Source   types.String `tfsdk:"source"`
	ReadOnly types.Bool   `tfsdk:"read_only"`
}

type containerConfigModel struct {
	Directory types.String `tfsdk:"directory"`
	Files     types.Map    `tfsdk:"files"`
}

type containerHealthModel struct {
	Command  types.List  `tfsdk:"command"`
	Interval types.Int64 `tfsdk:"interval_seconds"`
	Timeout  types.Int64 `tfsdk:"timeout_seconds"`
	Retries  types.Int64 `tfsdk:"retries"`
	Start    types.Int64 `tfsdk:"start_seconds"`
}

var (
	containerNetworkType = types.ObjectType{AttrTypes: map[string]attr.Type{"aliases": types.SetType{ElemType: types.StringType}}}
	containerMountType   = types.ObjectType{AttrTypes: map[string]attr.Type{"source": types.StringType, "read_only": types.BoolType}}
	containerConfigType  = types.ObjectType{AttrTypes: map[string]attr.Type{"directory": types.StringType, "files": types.MapType{ElemType: types.StringType}}}
	containerHealthType  = map[string]attr.Type{
		"command": types.ListType{ElemType: types.StringType}, "interval_seconds": types.Int64Type, "timeout_seconds": types.Int64Type,
		"retries": types.Int64Type, "start_seconds": types.Int64Type,
	}
)

func (r *containerResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_container"
}

func (r *containerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	words := func(description string) schema.ListAttribute {
		return schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: description}
	}
	seconds := func(byDefault, least int64, description string) schema.Int64Attribute {
		return schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(byDefault), Validators: []validator.Int64{utils.AtLeast(least)}, Description: fmt.Sprintf("%s Default %d.", description, byDefault)}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: `A container on the Docker daemon of the login, without Docker Compose. Its settings are only in Terraform: no file on the server has them.

Each container gets ` + "`no-new-privileges`" + `, and logs of at most 3 files of 10 MB. This resource has no setting for a published port, a privileged container or environment values. Put a secret in a file with ` + "`kilatera_owl_secret`" + ` and mount it. The text of ` + "`config`" + ` is in the state, so never put a secret there.

What an apply does:

- **Before a change**, ` + "`check`" + ` runs in a temporary container with the new image, mounts and files. That container has no network. If the check fails, nothing changes.
- **Only files of ` + "`config`" + ` changed:** the apply writes them, runs ` + "`check`" + ` and then ` + "`reload`" + ` in the running container. Without ` + "`reload`" + `, it replaces the container.
- **Another setting changed:** the apply replaces the container. If the new one is not healthy in time, the old one and its files come back.
- **The apply stopped in the middle:** the next plan shows ` + "`running`" + ` as false, and the next apply repairs it.

**Files that Terraform does not know:** the folder of ` + "`config`" + ` belongs to this resource. A file that somebody else puts directly in it shows in the plan, and the apply removes it. Its text does not go in the state. Folders in it stay. When a folder is new in ` + "`config`" + `, also after an import, the apply refuses unknown files, and files with other text than in ` + "`files`" + `.

Destroying it removes the container and the files of ` + "`config`" + `, and a folder of ` + "`config`" + ` only when it is empty. Volumes, images and the sources of ` + "`mounts`" + ` stay.

**Volumes without a name:** when a container has one, such as from ` + "`VOLUME`" + ` in its image, a plan that replaces the container warns. The new container does not use the data in it.

**An import** does not read ` + "`command`" + `, because a command can have a secret in it: the plan shows only that the container has another one. The names of its environment values show, and not the values. The command of its health check does go in the state. So do not import a container with a password or token in its health check. If the state ever had a secret, such as one that was imported before, replace the secret: older copies of the state still have it.

A fixed MAC address shows only when Docker tells it apart, which current versions do not. An import also does not show the limits of a disk in bytes or operations. A plan that replaces the container warns about ulimits, another runtime, and swap without a limit.

**When a new container is not healthy**, the error has the last 15 lines of its log. Terraform and CI show them, so a program must not write a secret to its log.

The server needs the ` + "`flock`" + ` and ` + "`base64`" + ` programs, which Ubuntu, Debian and Alpine have.`,
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required: true, Description: "Name of the container. Other containers on its networks reach it under this name. Another name replaces it.",
				Validators:    []validator.String{utils.Matches(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$`, "2 to 63 letters, digits, hyphens, dots or underscores, starting with a letter or digit")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"image": schema.StringAttribute{
				Required: true, Description: "Image with its tag, and best with its digest. It is downloaded only when the server does not have it, so a tag that moves changes nothing.",
				Validators: []validator.String{utils.Matches(`^[a-zA-Z0-9][a-zA-Z0-9./:@_-]*$`, "an image, such as nginx:1.30-alpine")},
			},
			"command": words("Command and its words. Default is the one of the image."),
			"networks": schema.MapNestedAttribute{
				Optional: true, Description: "Networks by name. They must exist. Without any, the container has no network.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"aliases": schema.SetAttribute{Optional: true, ElementType: types.StringType, Description: "More names for the container on this network."},
				}},
			},
			"mounts": schema.MapNestedAttribute{
				Optional: true, Description: "Files and folders of the server, by their path in the container. When a file that is mounted alone gets a new version, such as a new password, a running container keeps the old one until it restarts.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"source":    schema.StringAttribute{Required: true, Description: "Path on the server. It must exist. Only root should be able to change the folders above it: this resource does not check that. A user who can put a symbolic link in the path can give the container another file or folder.", Validators: []validator.String{isPath}},
					"read_only": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Whether the container can only read it. Default true."},
				}},
			},
			"config": schema.MapNestedAttribute{
				Optional: true, Description: "Folders with files that Terraform writes, by their path in the container. The container can only read them.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"directory": schema.StringAttribute{Required: true, Description: "Folder on the server, for this resource alone. It is made when it does not exist. It and the folders above it must belong to root, without write access for others or a symbolic link in the path.", Validators: []validator.String{isPath}},
					"files":     schema.MapAttribute{Required: true, ElementType: types.StringType, Description: "Text by file name. The apply removes every other file directly in the folder."},
				}},
			},
			"check":  words("Command that tests the config, such as [\"nginx\", \"-t\"]. It runs without the entrypoint of the image. In the temporary container it has no network, so it cannot look up names."),
			"reload": words("Command that loads a changed config in the running container, such as [\"nginx\", \"-s\", \"reload\"]. It needs config."),
			"healthcheck": schema.SingleNestedAttribute{
				Optional: true, Description: "How Docker sees whether the container works. Default is the one of the image. Without any, a container that runs for 3 seconds counts as healthy.",
				Attributes: map[string]schema.Attribute{
					"command":          schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "Command that succeeds when the container works. The image needs a shell, sh, because docker runs it in one."},
					"interval_seconds": seconds(30, 1, "Time between two checks."),
					"timeout_seconds":  seconds(30, 1, "How long one check may take."),
					"retries":          seconds(3, 1, "How many checks in a row fail before the container is unhealthy."),
					"start_seconds":    seconds(0, 0, "Time to start, in which a failed check does not count."),
				},
			},
			"restart": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(containerRestart), Description: "When Docker starts it again: no, always, unless-stopped, on-failure or on-failure:<count>. Default unless-stopped.",
				Validators: []validator.String{utils.Matches(`^(no|always|unless-stopped|on-failure(:[1-9][0-9]*)?)$`, "a restart policy: no, always, unless-stopped, on-failure or on-failure:<count>")},
			},
			"read_only":  schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), Description: "Whether the container cannot write outside its mounts. Default false."},
			"cap_drop":   schema.SetAttribute{Optional: true, ElementType: types.StringType, Description: "Linux capabilities that the container does not get, such as NET_RAW or ALL."},
			"memory_mb":  schema.Int64Attribute{Optional: true, Validators: []validator.Int64{utils.AtLeast(6)}, Description: "Memory limit in MB. The container gets no swap on top."},
			"cpus":       schema.Float64Attribute{Optional: true, Validators: []validator.Float64{utils.AtLeast(0.01)}, Description: "How many processors it may use, such as 0.5."},
			"pids_limit": schema.Int64Attribute{Optional: true, Validators: []validator.Int64{utils.AtLeast(1)}, Description: "How many processes and threads it may have."},
			"start_first": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Whether a replacement starts next to the old container, so that requests always have an answer. Default false: the old one stops first. **Never use it for a program that writes to a folder, such as a database**, because two containers then write at the same time. The new one gets its names on the networks when it is healthy. For that it leaves and joins each network once, so connections that it opened before break. Before the old one stops, it refuses new connections and ends the open ones. Its address can still be in an answer of the DNS then, so a client must try the next address when one refuses. Most clients do. This needs the `nsenter` and `iptables` programs on the server. Without them, a connection can break at that moment.",
			},
			"wait_seconds": seconds(containerWaitSeconds, 1, "How long to wait until a new container is healthy."),
			"running":      schema.BoolAttribute{Computed: true, Description: "Whether the container runs, is not unhealthy, and no apply stopped in the middle. When it is false, the next apply repairs it."},
			"unmanaged":    schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "What the container has on the server and this resource does not set, such as \"published port 80/tcp\" or \"environment TOKEN\", without values. Somebody else made it then. The next apply replaces the container with one without them."},
		},
	}
}

var (
	isFileName    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@%+-]*$`)
	isNetworkName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	isCapability  = regexp.MustCompile(`^[A-Z_]+$`)
)

func (r *containerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m containerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wrong := func(at path.Path, message string) {
		resp.Diagnostics.AddAttributeError(at, "Invalid value", message)
	}
	eachText := func(values []attr.Value, re *regexp.Regexp, at path.Path, want string) {
		for _, value := range values {
			if text, ok := value.(types.String); ok && !text.IsUnknown() && !re.MatchString(text.ValueString()) {
				wrong(at, fmt.Sprintf("%q is not %s.", text.ValueString(), want))
			}
		}
	}
	part := func(value attr.Value, name string) attr.Value {
		if object, ok := value.(types.Object); ok {
			return object.Attributes()[name]
		}
		return nil
	}
	for name, network := range m.Networks.Elements() {
		at := path.Root("networks").AtMapKey(name)
		if !isNetworkName.MatchString(name) || name == "host" || name == "none" || name == "default" {
			wrong(at, fmt.Sprintf("networks cannot have %q. Name a network that docker network ls shows, but not host or none.", name))
		}
		aliases, _ := part(network, "aliases").(types.Set)
		eachText(aliases.Elements(), isNetworkName, at, "a name for a network")
		if name == defaultNetwork && len(aliases.Elements()) > 0 {
			wrong(at, "The network bridge has no names for containers. Use a network of your own.")
		}
	}
	for target := range m.Mounts.Elements() {
		if !isContainerPath(target) {
			wrong(path.Root("mounts").AtMapKey(target), fmt.Sprintf("%q must be an absolute path in the container, without . or .. parts.", target))
		}
	}
	directories := map[string]bool{}
	for target, config := range m.Config.Elements() {
		at := path.Root("config").AtMapKey(target)
		if !isContainerPath(target) {
			wrong(at, fmt.Sprintf("%q must be an absolute path in the container, without . or .. parts.", target))
		}
		if _, both := m.Mounts.Elements()[target]; both {
			wrong(at, target+" is both in mounts and in config.")
		}
		if directory, ok := part(config, "directory").(types.String); ok && directory.ValueString() != "" {
			if directories[directory.ValueString()] {
				wrong(at, "Each entry of config needs one folder of its own.")
			}
			directories[directory.ValueString()] = true
		}
		if files, ok := part(config, "files").(types.Map); ok {
			for name := range files.Elements() {
				if !isFileName.MatchString(name) {
					wrong(at, fmt.Sprintf("%q is not a file name that config takes. It has letters, digits and . _ @ %% + -, and does not start with a dot or hyphen.", name))
				}
			}
		}
	}
	if command, ok := m.Healthcheck.Attributes()["command"].(types.List); ok && !command.IsUnknown() && len(command.Elements()) == 0 {
		wrong(path.Root("healthcheck").AtName("command"), "The command needs at least one word.")
	}
	if len(m.Reload.Elements()) > 0 && m.Config.IsNull() {
		wrong(path.Root("reload"), "reload does nothing without config.")
	}
	eachText(m.CapDrop.Elements(), isCapability, path.Root("cap_drop"), "a capability, such as NET_RAW")
}

func (r *containerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("running"), true)...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("unmanaged"), []string{})...)
	if req.State.Raw.IsNull() || r.remote == nil {
		return
	}
	var plan, state containerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() && plan.replaces(ctx, state) {
		r.warnOfLosses(ctx, state.Name.ValueString(), &resp.Diagnostics)
	}
}

// replaces is also true when a value is not known yet.
func (m containerModel) replaces(ctx context.Context, state containerModel) bool {
	var unknown diag.Diagnostics
	same := reflect.DeepEqual(m.settings(ctx, &unknown), state.settings(ctx, &unknown)) && !unknown.HasError()
	return !same || !m.Name.Equal(state.Name) || !state.Running.ValueBool() || len(state.Unmanaged.Elements()) > 0 ||
		!m.Config.Equal(state.Config) && len(m.Reload.Elements()) == 0
}

func (r *containerResource) warnOfLosses(ctx context.Context, name string, diags *diag.Diagnostics) {
	live, err := r.live(ctx, name, nil)
	if errors.Is(err, ssh.ErrMissing) {
		return
	}
	if err != nil {
		diags.AddError("Could not read the container "+name, err.Error())
		return
	}
	if ulimits := live.container.ulimits(); len(ulimits) > 0 {
		diags.AddWarning("The container "+name+" has ulimits", "A new container gets only the ulimits that the Docker of the server gives to each container. Check that the program does not need another value: "+strings.Join(ulimits, ", ")+".")
	}
	if settings := live.container.unprovable(); len(settings) > 0 {
		diags.AddWarning("The container "+name+" has settings that can go", "A new container gets only what the server gives to each container: "+strings.Join(settings, ", ")+".")
	}
	volumes := live.container.anonymousVolumes()
	if len(volumes) == 0 {
		return
	}
	var list []string
	for _, folder := range slices.Sorted(maps.Keys(volumes)) {
		list = append(list, fmt.Sprintf("%s (volume %s)", folder, volumes[folder]))
	}
	diags.AddWarning("The container "+name+" has data in a volume without a name", "A new container does not use it: "+strings.Join(list, ", ")+". The volume stays on the server until somebody removes it, such as with docker volume prune. To keep the data in use, copy it to a folder, and add that folder to mounts.")
}

// configFolder is one entry of config.
type configFolder struct {
	target, directory string
	files             map[string]string
}

// known are the files that Terraform wrote.
func (f configFolder) known() []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(f.files)) {
		if f.files[name] != notOurText {
			names = append(names, name)
		}
	}
	return names
}

func (m containerModel) folders(ctx context.Context, diags *diag.Diagnostics) []configFolder {
	var entries map[string]containerConfigModel
	diags.Append(m.Config.ElementsAs(ctx, &entries, false)...)
	var folders []configFolder
	for _, target := range slices.Sorted(maps.Keys(entries)) {
		folder := configFolder{target: target, directory: entries[target].Directory.ValueString()}
		diags.Append(entries[target].Files.ElementsAs(ctx, &folder.files, false)...)
		folders = append(folders, folder)
	}
	return folders
}

// settings are the ones of the plan or the state, in the form that settingsOf gives for the server.
func (m containerModel) settings(ctx context.Context, diags *diag.Diagnostics) containerSettings {
	s := containerSettings{
		image: m.Image.ValueString(), command: wordsIn(ctx, m.Command, diags), restart: m.Restart.ValueString(), readOnly: m.ReadOnly.ValueBool(),
		memoryMB: m.MemoryMB.ValueInt64(), nanoCPUs: int64(math.Round(m.CPUs.ValueFloat64() * 1e9)), pidsLimit: m.PidsLimit.ValueInt64(),
	}
	var capDrop []string
	diags.Append(m.CapDrop.ElementsAs(ctx, &capDrop, false)...)
	s.capDrop = capabilities(capDrop)

	var networks map[string]containerNetworkModel
	diags.Append(m.Networks.ElementsAs(ctx, &networks, false)...)
	for name, network := range networks {
		var aliases []string
		diags.Append(network.Aliases.ElementsAs(ctx, &aliases, false)...)
		aliases = slices.DeleteFunc(aliases, func(alias string) bool { return alias == m.Name.ValueString() })
		if s.networks == nil {
			s.networks = map[string][]string{}
		}
		s.networks[name] = sortedSet(aliases)
	}

	var mounts map[string]containerMountModel
	diags.Append(m.Mounts.ElementsAs(ctx, &mounts, false)...)
	all := map[string]containerMount{}
	for target, mount := range mounts {
		all[target] = containerMount{mount.Source.ValueString(), mount.ReadOnly.ValueBool()}
	}
	for _, folder := range m.folders(ctx, diags) {
		all[folder.target] = containerMount{folder.directory, true}
	}
	if len(all) > 0 {
		s.mounts = all
	}

	if !m.Healthcheck.IsNull() {
		var h containerHealthModel
		diags.Append(m.Healthcheck.As(ctx, &h, basetypes.ObjectAsOptions{})...)
		s.healthcheck = &containerHealthcheck{wordsIn(ctx, h.Command, diags), h.Interval.ValueInt64(), h.Timeout.ValueInt64(), h.Retries.ValueInt64(), h.Start.ValueInt64()}
	}
	return s
}

func wordsIn(ctx context.Context, list types.List, diags *diag.Diagnostics) []string {
	var words []string
	diags.Append(list.ElementsAs(ctx, &words, false)...)
	return emptyIsNil(words)
}

func textList(words []string) types.List {
	values := make([]attr.Value, len(words))
	for i, word := range words {
		values[i] = types.StringValue(word)
	}
	return types.ListValueMust(types.StringType, values)
}

func textSet(words []string) types.Set {
	if len(words) == 0 {
		return types.SetNull(types.StringType)
	}
	return types.SetValueMust(types.StringType, textList(words).Elements())
}

// show puts what is on the server in the model. A value that means the same keeps the form that it has.
func (m *containerModel) show(ctx context.Context, live *liveContainer, diags *diag.Diagnostics) {
	was := m.settings(ctx, diags)
	folders := m.folders(ctx, diags)
	if slices.Equal(was.command, []string{notOurCommand}) {
		was.command, m.Command = nil, types.ListNull(types.StringType)
	}
	got := settingsOf(live.container, live.image, m.Name.ValueString(), was)

	m.Image = types.StringValue(got.image)
	if !reflect.DeepEqual(got.command, was.command) {
		m.Command = types.ListNull(types.StringType)
		if got.command != nil {
			m.Command = textList([]string{notOurCommand})
		}
	}
	if !reflect.DeepEqual(got.networks, was.networks) {
		networks := map[string]attr.Value{}
		for name, aliases := range got.networks {
			networks[name] = types.ObjectValueMust(containerNetworkType.AttrTypes, map[string]attr.Value{"aliases": textSet(aliases)})
		}
		m.Networks = mapOrNull(containerNetworkType, networks)
	}
	if !reflect.DeepEqual(got.capDrop, was.capDrop) {
		m.CapDrop = textSet(got.capDrop)
	}
	m.Restart, m.ReadOnly = types.StringValue(got.restart), types.BoolValue(got.readOnly)
	m.MemoryMB, m.PidsLimit = numberOrNull(got.memoryMB), numberOrNull(got.pidsLimit)
	if got.nanoCPUs != was.nanoCPUs {
		m.CPUs = types.Float64Null()
		if got.nanoCPUs > 0 {
			m.CPUs = types.Float64Value(float64(got.nanoCPUs) / 1e9)
		}
	}
	if !reflect.DeepEqual(got.healthcheck, was.healthcheck) {
		m.Healthcheck = types.ObjectNull(containerHealthType)
		if h := got.healthcheck; h != nil {
			m.Healthcheck = types.ObjectValueMust(containerHealthType, map[string]attr.Value{
				"command": textList(h.command), "interval_seconds": types.Int64Value(h.interval), "timeout_seconds": types.Int64Value(h.timeout),
				"retries": types.Int64Value(h.retries), "start_seconds": types.Int64Value(h.startS),
			})
		}
	}

	configs, mounts := map[string]attr.Value{}, map[string]attr.Value{}
	for i, folder := range folders {
		if got.mounts[folder.target] != (containerMount{folder.directory, true}) {
			continue
		}
		files := map[string]attr.Value{}
		for name, text := range live.files[i] {
			files[name] = types.StringValue(text)
		}
		configs[folder.target] = types.ObjectValueMust(containerConfigType.AttrTypes, map[string]attr.Value{
			"directory": types.StringValue(folder.directory), "files": types.MapValueMust(types.StringType, files),
		})
	}
	for target, mount := range got.mounts {
		if configs[target] == nil {
			mounts[target] = types.ObjectValueMust(containerMountType.AttrTypes, map[string]attr.Value{
				"source": types.StringValue(mount.source), "read_only": types.BoolValue(mount.readOnly),
			})
		}
	}
	if len(configs) > 0 || len(folders) > 0 {
		m.Config = mapOrNull(containerConfigType, configs)
	}
	if len(mounts) > 0 || len(m.Mounts.Elements()) > 0 {
		m.Mounts = mapOrNull(containerMountType, mounts)
	}

	if m.StartFirst.IsNull() {
		m.StartFirst = types.BoolValue(false)
	}
	if m.WaitSeconds.IsNull() {
		m.WaitSeconds = types.Int64Value(containerWaitSeconds)
	}
	m.Running = types.BoolValue(live.works() && !live.unfinished)
	m.Unmanaged = textList(unmanagedOf(live.container, live.image))
}

func mapOrNull(of attr.Type, values map[string]attr.Value) types.Map {
	if len(values) == 0 {
		return types.MapNull(of)
	}
	return types.MapValueMust(of, values)
}

func numberOrNull(n int64) types.Int64 {
	if n == 0 {
		return types.Int64Null()
	}
	return types.Int64Value(n)
}

// liveContainer is what is on the server.
type liveContainer struct {
	container inspectedContainer
	image     *inspectedConfig
	// files has the text of each file by its name, in the order of the folders that were asked for.
	files                 []map[string]string
	unfinished, unclaimed bool
}

func (l *liveContainer) works() bool {
	health := l.container.State.Health
	return l.container.State.Status == "running" && (health == nil || health.Status != "unhealthy")
}

func (r *containerResource) run(ctx context.Context, stdin, action, name string, args ...string) (string, error) {
	return r.remote.Run(ctx, stdin, containerScript, append([]string{action, name}, args...)...)
}

func encode(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

func folderLines(folders []configFolder) string {
	var lines strings.Builder
	for i, folder := range folders {
		fmt.Fprintf(&lines, "folder %d %s\n", i, folder.directory)
		for _, name := range folder.known() {
			fmt.Fprintf(&lines, "file %d %s\n", i, name)
		}
	}
	return lines.String()
}

func (r *containerResource) live(ctx context.Context, name string, folders []configFolder) (*liveContainer, error) {
	out, err := r.run(ctx, folderLines(folders), "read", name)
	if err != nil {
		return nil, err
	}
	live := &liveContainer{files: make([]map[string]string, len(folders))}
	for i := range live.files {
		live.files[i] = map[string]string{}
	}
	for line := range strings.Lines(out) {
		if err := live.add(strings.Split(strings.TrimSuffix(line, "\n"), " ")); err != nil {
			return nil, fmt.Errorf("unexpected answer about the container %s: %w", name, err)
		}
	}
	if live.container.ID == "" {
		return nil, fmt.Errorf("docker gave no answer about the container %s", name)
	}
	return live, nil
}

// add takes one line of the script. Its words are in base64, because a file name can have spaces.
func (l *liveContainer) add(words []string) error {
	text := func(i int) (string, error) {
		if i >= len(words) {
			return "", errors.New("a line is too short")
		}
		decoded, err := base64.StdEncoding.DecodeString(words[i])
		return string(decoded), err
	}
	switch words[0] {
	case "unfinished":
		l.unfinished = true
	case "unclaimed":
		l.unclaimed = true
	case "container":
		answer, err := text(1)
		if err != nil {
			return err
		}
		var containers []inspectedContainer
		if err := json.Unmarshal([]byte(answer), &containers); err != nil || len(containers) != 1 {
			return fmt.Errorf("%d containers: %w", len(containers), err)
		}
		l.container = containers[0]
	case "image":
		answer, err := text(1)
		if err != nil {
			return err
		}
		var images []struct{ Config inspectedConfig }
		if err := json.Unmarshal([]byte(answer), &images); err != nil || len(images) != 1 {
			return fmt.Errorf("%d images: %w", len(images), err)
		}
		l.image = &images[0].Config
	case "text", "link", "unknown":
		if len(words) < 4 {
			return errors.New("a line is too short")
		}
		i, err := strconv.Atoi(words[1])
		if err != nil || i < 0 || i >= len(l.files) {
			return fmt.Errorf("there is no folder %q", words[1])
		}
		name, err := text(2)
		if err != nil {
			return err
		}
		l.files[i][name] = notOurText
		if words[0] == "text" {
			l.files[i][name], err = text(3)
		}
		return err
	default:
		return fmt.Errorf("a line that starts with %q", words[0])
	}
	return nil
}

// prepare refuses what cannot work, and puts the new files in a folder of their own. Nothing that runs changes.
func (r *containerResource) prepare(ctx context.Context, name, token string, want containerSettings, check []string, folders, before []configFolder) error {
	var in strings.Builder
	for network := range want.networks {
		fmt.Fprintf(&in, "network %s\n", network)
	}
	staged := map[string]string{}
	for i, folder := range folders {
		staged[folder.target] = fmt.Sprintf(containerStaged, name, i)
		fmt.Fprintf(&in, "folder %d %s\n", i, folder.directory)
		for file, text := range folder.files {
			fmt.Fprintf(&in, "file %d %s %s\n", i, file, encode(text))
		}
		for _, old := range before {
			if old.directory != folder.directory {
				continue
			}
			for file := range old.files {
				fmt.Fprintf(&in, "shown %d %s\n", i, encode(file))
			}
		}
	}
	for target, mount := range want.mounts {
		if staged[target] == "" {
			fmt.Fprintf(&in, "source %s\n", mount.source)
		}
	}
	args := []string{token, want.image}
	if len(check) > 0 {
		args = append(args, want.checkArguments(check, staged)...)
	}
	_, err := r.run(ctx, in.String(), "prepare", name, args...)
	return err
}

// apply brings the server to the plan. before is the state, or nil for a new container.
func (r *containerResource) apply(ctx context.Context, plan containerModel, before *containerModel, diags *diag.Diagnostics) error {
	name := plan.Name.ValueString()
	want, folders := plan.settings(ctx, diags), plan.folders(ctx, diags)
	check, reload := wordsIn(ctx, plan.Check, diags), wordsIn(ctx, plan.Reload, diags)
	var oldFolders []configFolder
	if before != nil {
		oldFolders = before.folders(ctx, diags)
	}
	if diags.HasError() {
		return errors.New("the settings could not be read")
	}
	wait := plan.WaitSeconds.ValueInt64()
	// The download of the image comes on top of the wait, and so do the steps around it.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Duration(wait)*time.Second+40*time.Minute)
	defer cancel()

	read := func() (*liveContainer, error) {
		live, err := r.live(ctx, name, folders)
		if errors.Is(err, ssh.ErrMissing) {
			return nil, nil
		}
		if err == nil && before == nil && !live.unclaimed && !live.unfinished {
			return nil, fmt.Errorf("the server has a container %s that Terraform did not make. Nothing changed. To take it over, run: terraform import kilatera_owl_container.<label> %s", name, name)
		}
		return live, err
	}
	if _, err := read(); err != nil {
		return err
	}
	if _, err := r.run(ctx, "", "recover", name, reload...); err != nil {
		return err
	}
	live, err := read()
	if err != nil {
		return err
	}

	id, sameFiles, replace := "", false, true
	if live != nil {
		id, sameFiles = live.container.ID, true
		for i, folder := range folders {
			sameFiles = sameFiles && maps.Equal(live.files[i], folder.files)
		}
		got := settingsOf(live.container, live.image, name, want)
		same := reflect.DeepEqual(got, want) && live.works() && len(unmanagedOf(live.container, live.image)) == 0
		if same && sameFiles {
			return r.forget(ctx, name, folders, oldFolders, diags)
		}
		replace = !same || len(reload) == 0
		if replace && live.container.HostConfig.AutoRemove {
			return fmt.Errorf("somebody started the container %[1]s with docker run --rm. Docker deletes it when it stops, so it could not come back after a failure. Nothing changed. Remove it yourself with docker rm --force %[1]s, and apply again", name)
		}
	}
	// Another apply can prepare its own files before this one uses them.
	token := rand.Text()
	if err := r.prepare(ctx, name, token, want, check, folders, oldFolders); err != nil {
		return err
	}
	if replace {
		way := "first"
		if live != nil {
			way = "after"
		}
		if live != nil && plan.StartFirst.ValueBool() && live.container.State.Status == "running" {
			way = "beside"
		}
		join, joinAgain := want.joins(name, way != "beside")
		args := append([]string{token, id, way, strconv.FormatInt(wait, 10), want.healthcheck.shell(), join, joinAgain}, want.createArguments(name, way != "beside")...)
		_, err = r.run(ctx, "", "replace", name, args...)
	} else {
		args := append(append([]string{token, id, strconv.Itoa(len(check))}, check...), reload...)
		_, err = r.run(ctx, "", "reload", name, args...)
	}
	if err != nil {
		return err
	}
	return r.forget(ctx, name, folders, oldFolders, diags)
}

// forget removes the files of folders that left the configuration. The container does not use them any more.
func (r *containerResource) forget(ctx context.Context, name string, folders, before []configFolder, diags *diag.Diagnostics) error {
	gone := slices.DeleteFunc(slices.Clone(before), func(old configFolder) bool {
		return slices.ContainsFunc(folders, func(f configFolder) bool { return f.directory == old.directory })
	})
	if len(gone) == 0 {
		return nil
	}
	if _, err := r.run(ctx, folderLines(gone), "remove", name, "folders"); err != nil {
		diags.AddWarning("Left files of "+name+" on the server", "The container works. Its old folder "+gone[0].directory+" could not be removed: "+err.Error())
	}
	return nil
}

func (r *containerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m containerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.Name.ValueString()
	if err := r.apply(ctx, m, nil, &resp.Diagnostics); err != nil {
		resp.Diagnostics.AddError("Could not make the container "+name, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	// Until now, a create that lost its connection could take this container over.
	if _, err := r.run(ctx, "", "claim", name); err != nil {
		resp.Diagnostics.AddWarning("Left a mark of the container "+name+" on the server", "The container works. /var/lib/kilatera/containers/"+name+"/unclaimed could not be removed: "+err.Error())
	}
}

func (r *containerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, before containerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &before)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// After an error the state keeps what it had, and the next plan reads the server.
	if err := r.apply(ctx, m, &before, &resp.Diagnostics); err != nil {
		resp.Diagnostics.AddError("Could not change the container "+m.Name.ValueString(), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *containerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m containerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	live, err := r.live(ctx, m.Name.ValueString(), m.folders(ctx, &resp.Diagnostics))
	if errors.Is(err, ssh.ErrMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the container "+m.Name.ValueString(), err.Error())
		return
	}
	m.show(ctx, live, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *containerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m containerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	folders := m.folders(ctx, &resp.Diagnostics)
	if _, err := r.run(ctx, folderLines(folders), "remove", m.Name.ValueString(), "all"); err != nil {
		resp.Diagnostics.AddError("Could not remove the container "+m.Name.ValueString(), err.Error())
	}
}

func (r *containerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}
