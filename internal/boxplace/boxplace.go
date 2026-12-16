// Package boxplace is a box session's place through agentworkspace's checkout
// maker, as workspace-mcp's box server (NewServer) makes it in process: Plan
// turns the box host's config and a session's request into the maker's options
// and the place's request, prepare checks the place can be made over the
// project, NewServer runs the profile's MCP units beside the place, and
// Lifecycle is the harness's client of the box's sweep, make, return and
// abandon tools.
package boxplace

import (
	"context"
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

// OfferPath is the offering binary's path in a place: the maker mounts
// Options.Dax there (checkout's offeringPath, unexported).
const OfferPath = "/usr/local/bin/workspace-offer"

// Word is the word of dax's command line that reaches workspace-mcp's
// command (`dax workspace-mcp ...`), which a place's offering and its
// egress sidecar are run by.
const Word = "workspace-mcp"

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
	// Client is the box client that makes the image ready (PrepareImage).
	// nil: &box.Client{Runner: box.CLI{}}. A nil Starting is set to Say.
	Client *box.Client
	// Environ is this machine's environment, nil for this process's, which a
	// unit's secrets are resolved in: without its credentials but those
	// PassEnv names, and without Never's whatever names them (the model's key's
	// variable among them), which no env: reference and no command: line reads.
	Environ, PassEnv, Never []string
	// LockDir holds the units' containers' locks; empty is
	// container.DefaultLockDir.
	LockDir string
	// StateDir is where the place maker keeps its places
	// (checkout.DockerOptions.StateDir); empty is the maker's default.
	StateDir string
	// Project is the session's project name, passed to the offering's
	// --project; "" omits it.
	Project string
	// Say is told each progress line: what the sweep did, the place made or
	// found, and its notes. nil says nothing.
	Say func(string)
	// Run runs a command line on this machine and answers what it wrote,
	// for asking a found persistent place's offering what it can run. nil
	// runs it.
	Run func(ctx context.Context, argv []string) ([]byte, error)
	// Found, when set, is told of a found persistent place whose program is
	// another version, for the error of a make that then fails.
	Found *FoundPlace
}

// Plan resolves o into the maker's options and the place's request. It
// refuses what a place cannot be: an MCP unit that mounts files, and a
// workspace unit with secrets, a command or a state directory. The other MCP
// units run beside the place (NewServer).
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
	if files := mounting(r.Units); len(files) > 0 {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: profile %q: the MCP units %s mount files, which a unit beside a place cannot; they run on the box host", r.Profile, strings.Join(files, ", "))
	}
	w := r.Workspace
	if err := checkWorkspace(w); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	sidecar := &container.ProxySidecar{Binary: o.Dax, Args: []string{Word, "box", "egress"}}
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
		StateDir:   o.StateDir,
	}
	return opts, req, nil
}

// checkWorkspace refuses a workspace unit the place maker cannot make. A
// workspace unit always mounts the project read-write, so only a state
// directory, which a place has none of, and any other project mount are refused.
// A build is no refusal: Resolve gives its tag as the image, and Open makes it.
func checkWorkspace(w box.Settings) error {
	switch {
	case w.Image == "":
		return fmt.Errorf("box: the workspace unit has no image")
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

// prepare is what a session's place is made or found over, before any place is
// swept, found or made: o planned, the workspace unit's image made ready (its
// progress said through say), the location checked against the home directory
// and the mounts, and the place maker over it. Open and NewServer both run it.
func prepare(ctx context.Context, o Options, say func(string)) (*checkout.DockerMaker, agentworkspace.MakeRequest, error) {
	opts, req, err := Plan(o)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, err
	}
	client := clientOf(o, say)
	r, err := o.Host.Resolve(o.Request)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	if err := client.PrepareImage(ctx, r.Workspace.Image, r.Workspace.Build); err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if err := box.CheckMounts(box.Spec{Dir: o.Location, Binary: o.Dax}, home); err != nil {
		return nil, agentworkspace.MakeRequest{}, err
	}
	m, err := checkout.NewDocker(opts)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: place maker: %w", err)
	}
	return m, req, nil
}

// clientOf is o's box client, which makes images ready, with say told of a
// pull or a build when it names no other.
func clientOf(o Options, say func(string)) *box.Client {
	client := o.Client
	if client == nil {
		client = &box.Client{Runner: box.CLI{}}
	}
	if client.Starting == nil {
		client.Starting = say
	}
	return client
}

// sayOf is o.Say, or a function that says nothing when it is nil.
func sayOf(o Options) func(string) {
	if o.Say == nil {
		return func(string) {}
	}
	return o.Say
}

// OfferArgs is the command the box server runs the place's offering by:
// dax's workspace-mcp serve over the made place's directory, with its
// descriptor, --host only for a descriptor with a host, --project only for
// a project name, and --observe. There is no --place-json: the box serves
// the made part of the statement itself. maxRead is the session's read
// limit, which is the offering's ceiling (--max-read) so that a session
// that asks for more than the default gets it; zero omits it.
func OfferArgs(made agentworkspace.Made, project string, maxRead int64) []string {
	d := made.Descriptor
	args := []string{OfferPath, Word, "serve", "--dir=" + d.Root, "--processes", "--kind=" + d.Kind, "--ref=" + d.Ref, "--instance=" + d.Instance}
	if d.Host != "" {
		args = append(args, "--host="+d.Host)
	}
	if project != "" {
		args = append(args, "--project="+project)
	}
	args = append(args, "--observe")
	if maxRead > 0 {
		args = append(args, "--max-read="+strconv.FormatInt(maxRead, 10))
	}
	return args
}

// Summary is what a return or abandon carried back, a few plain lines: each
// repository's landing or failure, the discards, the lost worktrees, the
// review items and the notes. "nothing to return" when there is none.
func Summary(r agentworkspace.Returned) string {
	var lines []string
	for _, rp := range r.Repos {
		var line string
		if rp.Err == "" {
			head := rp.Head
			if len(head) > 12 {
				head = head[:12]
			}
			switch {
			case rp.Branch == "":
				// Nothing landed: the repository's work is where it began.
				line = fmt.Sprintf("%s: no new work (at %s)", rp.Path, head)
			case rp.Commits == 1:
				line = fmt.Sprintf("%s: landed on %s at %s (1 commit)", rp.Path, rp.Branch, head)
			default:
				line = fmt.Sprintf("%s: landed on %s at %s (%d commits)", rp.Path, rp.Branch, head, rp.Commits)
			}
		} else {
			line = fmt.Sprintf("%s: not landed: %s", rp.Path, rp.Err)
			if rp.Retryable {
				line += " (retryable)"
			}
		}
		if rp.Bundle != "" {
			line += " bundle kept at " + rp.Bundle
		}
		if rp.Clone != "" {
			line += " clone kept at " + rp.Clone
		}
		lines = append(lines, line)
	}
	if r.Discards.Total > 0 {
		lines = append(lines, fmt.Sprintf("discarded %d files outside the repositories (%d bytes)", r.Discards.Total, r.Discards.Bytes))
	}
	if len(r.LostWorktrees) > 0 {
		lines = append(lines, "lost worktrees: "+strings.Join(r.LostWorktrees, ", "))
	}
	for _, item := range r.Review {
		lines = append(lines, fmt.Sprintf("review: %s: %s", item.Path, item.Reason))
	}
	lines = append(lines, r.Notes...)
	if len(lines) == 0 {
		return "nothing to return"
	}
	return strings.Join(lines, "\n")
}
