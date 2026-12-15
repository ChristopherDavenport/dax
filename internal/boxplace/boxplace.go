// Package boxplace wires dax's box config to agentworkspace's checkout maker:
// a box session's place is made, entered and returned through it. Plan turns
// the box host's config and a session's request into the maker's options and
// the place's request; making the place is the next part.
package boxplace

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/agentworkspace/ecosystem"
	"github.com/ChristopherDavenport/dax/internal/box"
)

// Options are what a session's place is made from.
type Options struct {
	Host       box.HostConfig          // the loaded box host config
	Request    box.Request             // the session's profile and tighten
	Mode       agentworkspace.MakeMode // clone or rw
	Persistent bool
	Location   string           // the project's directory, absolute and clean
	Workdir    string           // the directory the session started in, relative to Location ("" or ".")
	Dax        string           // absolute path of this dax binary
	Docker     container.Docker // nil: the real CLI
}

// Plan resolves o into the maker's options and the place's request. It
// refuses what the place maker does not run yet: a profile with MCP units, and
// a workspace unit with secrets, a command, a build or a state directory.
func Plan(o Options) (checkout.DockerOptions, agentworkspace.MakeRequest, error) {
	if !filepath.IsAbs(o.Location) || filepath.Clean(o.Location) != o.Location {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: location %q is not an absolute, clean path", o.Location)
	}
	if !filepath.IsAbs(o.Dax) {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: dax binary %q is not an absolute path", o.Dax)
	}
	r, err := o.Host.Resolve(o.Request)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	if len(r.Units) > 0 {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: profile %q has MCP units, which run on the box host; the place maker does not run them yet", r.Profile)
	}
	w := r.Workspace
	if err := checkWorkspace(w); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	sidecar := &container.ProxySidecar{Binary: o.Dax, Args: []string{"box", "egress"}}
	nw, networks, placeProxy, err := egressNetwork(w, sidecar)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	reqLimits, err := makeLimits(w.CPUs, w.Memory, w.Pids)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: the workspace unit's limits: %w", err)
	}
	maxLimits, err := makeLimits(o.Host.Limits.CPUs, o.Host.Limits.Memory, o.Host.Limits.Pids)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: the host's limits: %w", err)
	}
	rt := agentworkspace.Runtime(w.Runtime)
	if rt == "" {
		rt = agentworkspace.Runtime(o.Host.Runtime)
	}
	all, names, err := ecosystems(o.Location)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	req := agentworkspace.MakeRequest{
		Location:   o.Location,
		Workdir:    o.Workdir,
		Mode:       o.Mode,
		Image:      w.Image,
		Runtime:    rt,
		Limits:     reqLimits,
		Ecosystems: names,
		Network:    nw,
		Persistent: o.Persistent,
	}
	if err := req.Check(); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	opts := checkout.DockerOptions{
		Networks:   networks,
		PlaceProxy: placeProxy,
		FetchProxy: sidecar,
		Ecosystems: all,
		MaxLimits:  maxLimits,
		Offering:   o.Dax,
		Docker:     o.Docker,
	}
	return opts, req, nil
}

// HasUnits reports whether the session's profile, as h resolves r, names MCP units.
func HasUnits(h box.HostConfig, r box.Request) (bool, error) {
	res, err := h.Resolve(r)
	if err != nil {
		return false, fmt.Errorf("box: %w", err)
	}
	return len(res.Units) > 0, nil
}

// checkWorkspace refuses a workspace unit the place maker cannot make. A
// workspace unit always mounts the project read-write, so only a state
// directory, which a place has none of, and any other project mount are refused.
func checkWorkspace(w box.Settings) error {
	switch {
	case w.Image == "":
		return fmt.Errorf("box: the workspace unit has no image")
	case w.Build != nil:
		return fmt.Errorf("box: the workspace unit's build: the place maker runs an image it is given, not one it builds")
	case len(w.Secrets) > 0:
		return fmt.Errorf("box: the workspace unit's secrets: a place is given none")
	case len(w.Command) > 0:
		return fmt.Errorf("box: the workspace unit's command: a workspace unit runs dax's own tools, not a command")
	case w.Files.State != "":
		return fmt.Errorf("box: the workspace unit's files.state: a place has no state directory")
	case w.Files.Project != "" && w.Files.Project != box.FilesRW:
		return fmt.Errorf("box: the workspace unit's files.project %q: a place mounts the project read-write", w.Files.Project)
	}
	return nil
}

// egressNetwork is the place's network for w's internet, the networks the
// maker lists for it, and the egress sidecar an allow network goes through.
// Off, and no internet named, is a network with no route out and no sidecar.
func egressNetwork(w box.Settings, sidecar *container.ProxySidecar) (*agentworkspace.PlaceNetwork, []string, *container.ProxySidecar, error) {
	none := string(container.NetworkNone)
	allow := string(container.NetworkAllow)
	switch w.Rules.Internet {
	case "", box.InternetOff:
		return &agentworkspace.PlaceNetwork{Mode: none}, []string{none}, nil, nil
	case box.InternetAllow:
		return &agentworkspace.PlaceNetwork{Mode: allow, Hosts: slices.Clone(w.Rules.Allow)}, []string{none, allow}, sidecar, nil
	case box.InternetOn:
		return &agentworkspace.PlaceNetwork{Mode: allow, Hosts: []string{"*"}}, []string{none, allow}, sidecar, nil
	}
	return nil, nil, nil, fmt.Errorf("box: the workspace unit's internet %q: want off, on or allow", w.Rules.Internet)
}

// ecosystems are the maker's ecosystems, the shipped ones, and the names of
// those the project under location is.
func ecosystems(location string) ([]ecosystem.Ecosystem, []string, error) {
	all, err := ecosystem.Defaults()
	if err != nil {
		return nil, nil, fmt.Errorf("box: ecosystems: %w", err)
	}
	root, err := os.OpenRoot(location)
	if err != nil {
		return nil, nil, fmt.Errorf("box: location %q: %w", location, err)
	}
	defer root.Close()
	var names []string
	for _, e := range ecosystem.Detect(root) {
		names = append(names, e.Name())
	}
	return all, names, nil
}

// makeLimits is the maker's limits for a CPU count, a docker memory size and a
// process count. A zero or empty field is not set.
func makeLimits(cpus float64, memory string, pids int64) (agentworkspace.MakeLimits, error) {
	mem, err := parseMemory(memory)
	if err != nil {
		return agentworkspace.MakeLimits{}, err
	}
	return agentworkspace.MakeLimits{CPUs: cpus, MemoryBytes: mem, PIDs: int(pids)}, nil
}

// sizeRef is a size as docker takes it: decimal digits and an optional unit.
var sizeRef = regexp.MustCompile(`^([0-9]+)([bkmgBKMG]?)$`)

// parseMemory is a docker memory size in bytes: "" is 0, and a decimal
// integer with an optional b, k, m or g (either case, base 1024) is the
// number of those units. Anything else is an error.
//
// internal/box's parseSize does the same and is unexported; this copy keeps
// the change to this package.
func parseMemory(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	m := sizeRef.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("memory %q: want a size as docker takes it (4g, 512m)", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("memory %q: %w", s, err)
	}
	shift := map[string]uint{"": 0, "b": 0, "k": 10, "m": 20, "g": 30}[strings.ToLower(m[2])]
	if n > (1<<62)>>shift {
		return 0, fmt.Errorf("memory %q: too large", s)
	}
	return n << shift, nil
}
