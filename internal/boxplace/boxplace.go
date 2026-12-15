// Package boxplace wires dax's box config to agentworkspace's checkout maker:
// a box session's place is made, found, entered and returned through it. Plan
// turns the box host's config and a session's request into the maker's options
// and the place's request; Open makes or finds the place, and a Place enters
// it (Argv) and returns or abandons it.
package boxplace

import (
	"context"
	"encoding/json"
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
	// Project is the session's project name, passed to execute's --project;
	// "" omits it.
	Project string
	// Say is told each progress line: what the sweep did, the place made or
	// found, and its notes. nil says nothing.
	Say func(string)
}

// Plan resolves o into the maker's options and the place's request. It
// refuses what the place maker does not run yet: a profile with MCP units, and
// a workspace unit with secrets, a command or a state directory.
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

// Place is a box session's place, made or found again, held by this process.
type Place struct {
	maker   *checkout.DockerMaker
	made    agentworkspace.Made
	found   bool
	project string
}

// Made is the place as the maker made it.
func (p *Place) Made() agentworkspace.Made { return p.made }

// Found is whether the place is a persistent one found running, not made now.
func (p *Place) Found() bool { return p.found }

// Open makes the session's place, or finds a persistent one still running. It
// plans o, makes the workspace unit's image ready, refuses a location at or
// above home, sweeps the places left behind (said, not returned as an error)
// and then finds or makes the place. Progress is said through o.Say.
func Open(ctx context.Context, o Options) (*Place, error) {
	say := sayOf(o)
	m, req, err := prepare(ctx, o, say)
	if err != nil {
		return nil, err
	}
	swept, err := m.Sweep(ctx)
	for _, s := range swept {
		line := fmt.Sprintf("place %s: %s", s.ID, s.Action)
		if s.Err != "" {
			line += " (" + s.Err + ")"
		}
		say(line)
		if s.Returned != nil {
			say(indent(Summary(*s.Returned)))
		}
	}
	if err != nil {
		say("sweep: " + err.Error())
	}
	if req.Persistent {
		made, ok, err := m.Persistent(ctx, o.Location)
		if err != nil {
			return nil, fmt.Errorf("box: %w", err)
		}
		if ok {
			say(fmt.Sprintf("place %s found running (persistent); it keeps the image, mode and network it was made with: /return or /abandon it to take a changed config", made.ID))
			return &Place{maker: m, made: made, found: true, project: o.Project}, nil
		}
	}
	made, err := m.Make(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("box: make place: %w", err)
	}
	say(fmt.Sprintf("place %s made over %s (%s, %s, network %s)", made.ID, o.Location, req.Mode, req.Runtime, networkMode(req.Network)))
	for _, n := range made.Notes {
		say(n)
	}
	return &Place{maker: m, made: made, project: o.Project}, nil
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
	client := o.Client
	if client == nil {
		client = &box.Client{Runner: box.CLI{}}
	}
	if client.Starting == nil {
		client.Starting = say
	}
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

// sayOf is o.Say, or a function that says nothing when it is nil.
func sayOf(o Options) func(string) {
	if o.Say == nil {
		return func(string) {}
	}
	return o.Say
}

// networkMode is a place network's mode, "" when it names none.
func networkMode(n *agentworkspace.PlaceNetwork) string {
	if n == nil {
		return ""
	}
	return n.Mode
}

// indent puts two spaces before each line of s.
func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// Argv is the docker command line that runs the offering's execute in the
// place's live container, interactive, from its workdir: what a session's
// tools reach the place through.
func (p *Place) Argv(ctx context.Context) ([]string, error) {
	argv, err := offerArgs(p.made, p.project)
	if err != nil {
		return nil, err
	}
	return p.maker.ExecArgv(ctx, p.made.ID, checkout.ExecRequest{Interactive: true, Argv: argv})
}

// offerArgs is the command the place runs: the offering's execute for the
// place's descriptor and statement. --host is given only for a descriptor with
// a host, and --project only for a project name.
func offerArgs(made agentworkspace.Made, project string) ([]string, error) {
	place, err := json.Marshal(made.Place)
	if err != nil {
		return nil, fmt.Errorf("box: the place statement: %w", err)
	}
	return append(execArgs(made, project), "--place-json", string(place), "--observe"), nil
}

// serverOfferArgs is the command the box server runs the place's offering by:
// offerArgs without --place-json, because the box serves the made part of the
// statement itself. It cannot fail: nothing in it is marshalled.
func serverOfferArgs(made agentworkspace.Made, project string) []string {
	return append(execArgs(made, project), "--observe")
}

// execArgs is the offering's execute for the place's descriptor, with --host
// only for a descriptor with a host and --project only for a project name.
func execArgs(made agentworkspace.Made, project string) []string {
	d := made.Descriptor
	args := []string{OfferPath, "execute", "--root", d.Root, "--kind", d.Kind, "--ref", d.Ref, "--instance", d.Instance}
	if d.Host != "" {
		args = append(args, "--host", d.Host)
	}
	if project != "" {
		args = append(args, "--project", project)
	}
	return args
}

// Return brings the place's work back to its location.
func (p *Place) Return(ctx context.Context) (agentworkspace.Returned, error) {
	return p.maker.Return(ctx, p.made.ID)
}

// Abandon ends the place and brings back what its return can.
func (p *Place) Abandon(ctx context.Context) (agentworkspace.Returned, error) {
	return p.maker.Abandon(ctx, p.made.ID)
}

// Fetch brings files from outside into the place, as the maker does for req.
func (p *Place) Fetch(ctx context.Context, req agentworkspace.FetchRequest) (agentworkspace.FetchResult, error) {
	return p.maker.Fetch(ctx, p.made.ID, req)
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
