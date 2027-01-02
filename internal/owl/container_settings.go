package owl

import (
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

// containerSettings is what decides whether a container has to be replaced. Lists that have no order are sorted, and empty ones are nil.
type containerSettings struct {
	image       string
	command     []string
	networks    map[string][]string
	mounts      map[string]containerMount
	healthcheck *containerHealthcheck
	restart     string
	readOnly    bool
	capDrop     []string
	memoryMB    int64
	nanoCPUs    int64
	pidsLimit   int64
}

type containerMount struct {
	source   string
	readOnly bool
}

type containerHealthcheck struct {
	command                            []string
	interval, timeout, retries, startS int64
}

// shell is how docker takes the command: it has no option for a list of words.
func (h *containerHealthcheck) shell() string {
	if h == nil {
		return ""
	}
	words := make([]string, len(h.command))
	for i, word := range h.command {
		words[i] = ssh.Quote(word)
	}
	return strings.Join(words, " ")
}

var quotedWords = regexp.MustCompile(`^'(?:[^']|'\\'')*'(?: '(?:[^']|'\\'')*')*$`)

// wordsOf is the reverse of shell. A command that a person wrote becomes sh -c.
func wordsOf(shell string) []string {
	if !quotedWords.MatchString(shell) {
		return []string{"sh", "-c", shell}
	}
	const inner = "\x00"
	words := strings.Split(strings.ReplaceAll(shell, `'\''`, inner), "' '")
	for i, word := range words {
		words[i] = strings.ReplaceAll(strings.Trim(word, "'"), inner, "'")
	}
	return words
}

// safeguards apply to every container, also the one of a check.
func (s containerSettings) safeguards() []string {
	args := []string{"--security-opt", "no-new-privileges"}
	if s.readOnly {
		args = append(args, "--read-only")
	}
	for _, capability := range s.capDrop {
		args = append(args, "--cap-drop", capability)
	}
	if s.memoryMB > 0 {
		memory := strconv.FormatInt(s.memoryMB, 10) + "m"
		args = append(args, "--memory", memory, "--memory-swap", memory)
	}
	if s.nanoCPUs > 0 {
		args = append(args, "--cpus", strconv.FormatFloat(float64(s.nanoCPUs)/1e9, 'f', -1, 64))
	}
	if s.pidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.FormatInt(s.pidsLimit, 10))
	}
	return args
}

func mountArgument(target string, m containerMount) []string {
	option := "type=bind,source=" + m.source + ",target=" + target
	if m.readOnly {
		option += ",readonly"
	}
	return []string{"--mount", option}
}

// createArguments are the values of docker create. This is the place where a setting reaches docker; settingsOf reads it back.
func (s containerSettings) createArguments(name string, withAliases bool) []string {
	args := append(s.safeguards(), "--cgroupns", "private", "--shm-size", strconv.FormatInt(sharedMemory, 10), "--log-driver", "json-file", "--log-opt", "max-size=10m", "--log-opt", "max-file=3", "--restart", s.restart)
	for _, target := range slices.Sorted(maps.Keys(s.mounts)) {
		args = append(args, mountArgument(target, s.mounts[target])...)
	}
	if h := s.healthcheck; h != nil {
		seconds := func(n int64) string { return (time.Duration(n) * time.Second).String() }
		args = append(args, "--health-cmd", h.shell(), "--health-interval", seconds(h.interval), "--health-timeout", seconds(h.timeout),
			"--health-retries", strconv.FormatInt(h.retries, 10), "--health-start-period", seconds(h.startS))
	}
	networks := slices.Sorted(maps.Keys(s.networks))
	if len(networks) == 0 {
		args = append(args, "--network", "none")
	} else {
		args = append(args, "--network", networks[0])
		if withAliases {
			for _, alias := range s.aliasesOn(networks[0], name) {
				args = append(args, "--network-alias", alias)
			}
		}
	}
	return append(append(args, s.image), s.command...)
}

// The name is an alias too, so that it has an answer while the old and the new container change names.
func (s containerSettings) aliasesOn(network, name string) []string {
	if network == defaultNetwork {
		return nil
	}
	return append([]string{name}, s.networks[network]...)
}

// joins are the networks for after docker create, which takes only the first. When the aliases come later, joinAgain has the networks that get them.
func (s containerSettings) joins(name string, withAliases bool) (join, joinAgain string) {
	var first, again []string
	for i, network := range slices.Sorted(maps.Keys(s.networks)) {
		line := strings.Join(append([]string{network}, s.aliasesOn(network, name)...), " ")
		if i > 0 && withAliases {
			first = append(first, line)
		} else if i > 0 {
			first = append(first, network)
		}
		if !withAliases && network != defaultNetwork {
			again = append(again, line)
		}
	}
	return strings.Join(first, "\n"), strings.Join(again, "\n")
}

// checkArguments are the values of docker run for the check, with the folders of the new files in place of the real ones.
func (s containerSettings) checkArguments(check []string, staged map[string]string) []string {
	args := append([]string{"--network", "none"}, s.safeguards()...)
	for _, target := range slices.Sorted(maps.Keys(s.mounts)) {
		m := containerMount{s.mounts[target].source, true}
		if folder, ok := staged[target]; ok {
			m.source = folder
		}
		args = append(args, mountArgument(target, m)...)
	}
	return append(append(args, "--entrypoint", check[0], s.image), check[1:]...)
}

// inspectedContainer is the part of docker container inspect that a setting or a safeguard needs.
type inspectedContainer struct {
	ID    string `json:"Id"`
	State struct {
		Status string
		Health *struct{ Status string }
	}
	Config     inspectedConfig
	HostConfig struct {
		NetworkMode, PidMode, IpcMode, UTSMode           string
		UsernsMode, CgroupnsMode, CpusetCpus, CpusetMems string
		RestartPolicy                                    struct {
			Name              string
			MaximumRetryCount int
		}
		LogConfig struct {
			Type   string
			Config map[string]string
		}
		ReadonlyRootfs, Privileged, PublishAllPorts  bool
		AutoRemove                                   bool
		Init                                         *bool
		CapAdd, CapDrop, SecurityOpt                 []string
		GroupAdd, DNS, ExtraHosts, DeviceCgroupRules []string
		Memory, MemoryReservation, NanoCpus, ShmSize int64
		MemorySwap, CPUQuota, CPUPeriod, CPUShares   int64
		CPURealtimePeriod, CPURealtimeRuntime        int64
		BlkioWeight, OomScoreAdj                     int64
		MemorySwappiness                             *int64
		OomKillDisable                               *bool
		DNSSearch, DNSOptions, Links                 []string
		CgroupParent, Runtime                        string
		Ulimits                                      []struct{ Name string }
		PidsLimit                                    *int64
		PortBindings                                 map[string]any
		Tmpfs, Sysctls                               map[string]string
		Devices, DeviceRequests                      []any
	}
	Mounts []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
	NetworkSettings struct {
		Networks map[string]struct {
			Aliases    []string
			DriverOpts map[string]string
			IPAMConfig *struct{ IPv4Address, IPv6Address string }
		}
	}
}

func (c inspectedContainer) shortID() string { return c.ID[:min(12, len(c.ID))] }

type inspectedConfig struct {
	Image, User, WorkingDir, Hostname, StopSignal string
	Domainname, MacAddress                        string
	Tty, OpenStdin                                bool
	Env, Cmd, Entrypoint                          []string
	Labels                                        map[string]string
	Volumes                                       map[string]struct{}
	Healthcheck                                   *inspectedHealthcheck
	StopTimeout                                   *int64
}

type inspectedHealthcheck struct {
	Test                                    []string
	Interval, Timeout, StartPeriod, Retries int64
}

func (h *inspectedHealthcheck) settings() *containerHealthcheck {
	if h == nil || len(h.Test) == 0 {
		return nil
	}
	got := containerHealthcheck{h.Test, secondsOr(h.Interval, 30), secondsOr(h.Timeout, 30), h.Retries, secondsOr(h.StartPeriod, 0)}
	switch h.Test[0] {
	case "CMD":
		got.command = h.Test[1:]
	case "CMD-SHELL":
		got.command = wordsOf(strings.Join(h.Test[1:], " "))
	}
	if got.retries == 0 {
		got.retries = 3
	}
	return &got
}

// secondsOr rounds up, so that a part of a second shows as a difference.
func secondsOr(nanoseconds, whenZero int64) int64 {
	if nanoseconds == 0 {
		return whenZero
	}
	return upTo(nanoseconds, int64(time.Second))
}

func upTo(n, unit int64) int64 { return (n + unit - 1) / unit }

const (
	defaultNetwork = "bridge"
	sharedMemory   = 64 << 20
)

var containerPathWords = regexp.MustCompile(`^(/[A-Za-z0-9_.@%+-]+)+$`)

// isContainerPath refuses a path that Docker would write in another way, because every plan would then show a change.
func isContainerPath(target string) bool {
	return containerPathWords.MatchString(target) && path.Clean(target) == target
}

var anonymousVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)

// anonymousVolumes are the names of these volumes by their path in the container.
func (c inspectedContainer) anonymousVolumes() map[string]string {
	found := map[string]string{}
	for _, m := range c.Mounts {
		if m.Type == "volume" && anonymousVolume.MatchString(m.Name) {
			found[m.Destination] = m.Name
		}
	}
	return found
}

// ulimits are also the ones that the daemon gives to each container, so they cannot be a difference.
func (c inspectedContainer) ulimits() []string {
	var names []string
	for _, limit := range c.HostConfig.Ulimits {
		names = append(names, limit.Name)
	}
	return sortedSet(names)
}

// unprovable are settings that the server also gives to each container, so they cannot be a difference.
func (c inspectedContainer) unprovable() []string {
	var found []string
	if runtime := c.HostConfig.Runtime; runtime != "" && runtime != "runc" {
		found = append(found, "runtime "+runtime)
	}
	if c.HostConfig.Memory > 0 && c.HostConfig.MemorySwap < 0 {
		found = append(found, "swap without a limit")
	}
	return found
}

// settingsOf reads the settings of a container. What the image gives counts as not set, unless want has the same value.
func settingsOf(c inspectedContainer, image *inspectedConfig, name string, want containerSettings) containerSettings {
	got := containerSettings{
		image: c.Config.Image, command: emptyIsNil(c.Config.Cmd), restart: c.HostConfig.RestartPolicy.Name, readOnly: c.HostConfig.ReadonlyRootfs,
		capDrop: capabilities(c.HostConfig.CapDrop), memoryMB: upTo(c.HostConfig.Memory, 1<<20), nanoCPUs: c.HostConfig.NanoCpus,
		healthcheck: c.Config.Healthcheck.settings(),
	}
	if want.command == nil && (image == nil || slices.Equal(got.command, image.Cmd)) {
		got.command = nil
	}
	if want.healthcheck == nil {
		if image == nil || reflect.DeepEqual(got.healthcheck, image.Healthcheck.settings()) {
			got.healthcheck = nil
		} else if got.healthcheck == nil {
			got.healthcheck = &containerHealthcheck{command: []string{"NONE"}}
		}
	}
	if got.restart == "" {
		got.restart = "no"
	}
	if count := c.HostConfig.RestartPolicy.MaximumRetryCount; count > 0 {
		got.restart += ":" + strconv.Itoa(count)
	}
	if limit := c.HostConfig.PidsLimit; limit != nil && *limit > 0 {
		got.pidsLimit = *limit
	}
	for network, endpoint := range c.NetworkSettings.Networks {
		if network == "none" {
			continue
		}
		var aliases []string
		for _, alias := range endpoint.Aliases {
			// Older versions of Docker list the start of the id as an alias.
			if alias != name && alias != c.shortID() {
				aliases = append(aliases, alias)
			}
		}
		if got.networks == nil {
			got.networks = map[string][]string{}
		}
		got.networks[network] = sortedSet(aliases)
	}
	for _, m := range c.Mounts {
		source := m.Source
		if m.Type == "volume" {
			source = m.Name
		}
		if m.Type == "tmpfs" || m.Type == "volume" && anonymousVolume.MatchString(m.Name) {
			continue
		}
		if got.mounts == nil {
			got.mounts = map[string]containerMount{}
		}
		got.mounts[m.Destination] = containerMount{source, !m.RW}
	}
	return got
}

// unmanagedOf names what a container has and this resource does not set. Values can be secret, so they stay out.
func unmanagedOf(c inspectedContainer, image *inspectedConfig) []string {
	h := c.HostConfig
	var found []string
	add := func(present bool, what string) {
		if present {
			found = append(found, what)
		}
	}
	hasNoNewPrivileges := false
	for _, option := range h.SecurityOpt {
		if regexp.MustCompile(`^no-new-privileges([:=]true)?$`).MatchString(option) {
			hasNoNewPrivileges = true
			continue
		}
		key, _, _ := strings.Cut(strings.Replace(option, ":", "=", 1), "=")
		add(true, "security option "+key)
	}
	add(!hasNoNewPrivileges, "no-new-privileges is off")
	add(h.LogConfig.Type != "json-file" || h.LogConfig.Config["max-size"] != "10m" || h.LogConfig.Config["max-file"] != "3", "other limits of the log")
	add(h.Privileged, "privileged")
	add(h.AutoRemove, "removal when it stops")
	add(h.PublishAllPorts, "published ports")
	for port := range h.PortBindings {
		add(true, "published port "+port)
	}
	for _, capability := range capabilities(h.CapAdd) {
		add(true, "capability "+capability)
	}
	add(strings.HasPrefix(h.NetworkMode, "container:"), "network of another container")
	for _, mode := range []string{h.PidMode, h.IpcMode, h.UTSMode} {
		add(mode == "host" || strings.HasPrefix(mode, "container:"), "namespace of the host or another container")
	}
	add(h.UsernsMode == "host", "user namespace of the host")
	add(h.CgroupnsMode == "host", "cgroup namespace of the host")
	add(h.CpusetCpus != "" || h.CpusetMems != "", "a set of processors or memory")
	add(h.ShmSize != sharedMemory, "size of the shared memory")
	add(h.MemoryReservation > 0, "memory reservation")
	add(h.MemorySwap > 0 && h.MemorySwap != h.Memory || h.MemorySwappiness != nil && *h.MemorySwappiness >= 0, "swap")
	add(h.CPUQuota != 0 || h.CPUPeriod != 0 || h.CPUShares != 0 || h.CPURealtimePeriod != 0 || h.CPURealtimeRuntime != 0, "processor quota or shares")
	add(h.BlkioWeight != 0, "disk weight")
	add(h.OomScoreAdj != 0 || h.OomKillDisable != nil && *h.OomKillDisable, "out-of-memory settings")
	add(h.CgroupParent != "", "parent cgroup")
	add(len(h.DNSSearch)+len(h.DNSOptions) > 0, "DNS search or options")
	add(len(h.Links) > 0, "links to other containers")
	add(c.Config.Domainname != "", "domain name")
	add(c.Config.MacAddress != "", "fixed address")
	for _, endpoint := range c.NetworkSettings.Networks {
		add(endpoint.IPAMConfig != nil && (endpoint.IPAMConfig.IPv4Address != "" || endpoint.IPAMConfig.IPv6Address != ""), "fixed address")
		add(len(endpoint.DriverOpts) > 0, "options of a network")
	}
	add(c.Config.Tty || c.Config.OpenStdin, "terminal or open input")
	add(c.Config.StopTimeout != nil, "stop timeout")
	add(h.Init != nil && *h.Init, "init")
	add(len(h.GroupAdd) > 0, "extra groups")
	add(len(h.DNS) > 0, "DNS servers")
	add(len(h.ExtraHosts) > 0, "extra hosts")
	add(len(h.Sysctls) > 0, "sysctls")
	add(len(h.Devices)+len(h.DeviceRequests) > 0, "devices")
	add(len(h.DeviceCgroupRules) > 0, "device cgroup rules")
	for folder := range h.Tmpfs {
		add(true, "tmpfs "+folder)
	}
	for _, m := range c.Mounts {
		add(m.Type == "tmpfs" && h.Tmpfs[m.Destination] == "", "tmpfs "+m.Destination)
	}
	// As long as Compose knows the container, its down removes it.
	add(c.Config.Labels["com.docker.compose.project"] != "", "a Compose project")
	add(h.NetworkMode != "host" && c.Config.Hostname != "" && c.Config.Hostname != c.shortID(), "hostname")
	if image != nil {
		ofImage := map[string]bool{}
		for folder := range image.Volumes {
			ofImage[path.Clean(folder)] = true
		}
		for folder := range c.anonymousVolumes() {
			add(!ofImage[folder], "anonymous volume "+folder)
		}
		add(c.Config.User != image.User, "user")
		add(!slices.Equal(c.Config.Entrypoint, image.Entrypoint), "entrypoint")
		add(path.Clean("/"+c.Config.WorkingDir) != path.Clean("/"+image.WorkingDir), "working folder")
		add(c.Config.StopSignal != image.StopSignal, "stop signal")
		for label, value := range c.Config.Labels {
			ofImage, known := image.Labels[label]
			add(!strings.HasPrefix(label, "com.docker.compose.") && (!known || ofImage != value), "label "+label)
		}
		for _, variable := range c.Config.Env {
			key, _, _ := strings.Cut(variable, "=")
			// Docker adds a PATH and the proxies of its own settings.
			fromDocker := strings.HasSuffix(strings.ToUpper(key), "_PROXY") || key == "PATH"
			add(!fromDocker && !slices.Contains(image.Env, variable), "environment "+key)
		}
	}
	return sortedSet(found)
}

func capabilities(names []string) []string {
	var got []string
	for _, name := range names {
		name = strings.TrimPrefix(strings.ToUpper(name), "CAP_")
		if name == "ALL" {
			return []string{name}
		}
		got = append(got, name)
	}
	return sortedSet(got)
}

func sortedSet(values []string) []string {
	return emptyIsNil(slices.Compact(slices.Sorted(slices.Values(values))))
}

func emptyIsNil(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return values
}
