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
	"slices"
	"strconv"
	"strings"

	"github.com/ChristopherDavenport/agentecosystem"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/agentworkspace/ecosystem"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/workspace-mcp/place"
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
	Host       boxconfig.HostConfig    // the loaded box host config
	Request    boxconfig.Request       // the session's profile and tighten
	Mode       agentworkspace.MakeMode // clone or rw
	Persistent bool
	Location   string           // the project's directory, absolute and clean
	Workdir    string           // the directory the session started in, relative to Location ("" or ".")
	Dax        string           // absolute path of this dax binary
	Docker     container.Docker // nil: the real CLI
	// Images makes the images ready (PrepareImage).
	// nil: &Images{Runner: CLI{}}. A nil Starting is set to Say.
	Images *Images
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
	// LooksSecret says which ignored files a clone place leaves out
	// (checkout.DockerOptions.LooksSecret); nil leaves out none.
	LooksSecret func(path string) bool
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
// units run beside the place (NewServer). The error names the unit, the
// field and what to do instead.
func Plan(ctx context.Context, o Options) (checkout.DockerOptions, agentworkspace.MakeRequest, error) {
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
	if _, err := EcosystemChecks(r); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	if _, err := LanguageServers(r); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	if err := refuseMounts(r.Profile, r.Units); err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	w := r.Workspace
	if err := checkWorkspace(r.Profile, w); err != nil {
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
	all, found, err := ecosystems(ctx, o.Location)
	if err != nil {
		return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, err
	}
	var names, by []string
	for _, e := range found {
		names = append(names, e.Name)
		by = append(by, e.Name+" ("+e.Detected+")")
	}
	if len(by) > 0 {
		sayOf(o)("box: ecosystems: " + strings.Join(by, ", "))
	}
	// The session's directory is the project's own: "." is no directory below the
	// location, and the box derives checks only for a place that starts at it.
	workdir := o.Workdir
	if workdir == "." {
		workdir = ""
	}
	req := agentworkspace.MakeRequest{
		Location:   o.Location,
		Workdir:    workdir,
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
		MaxPlaces:  maxPlaces,
		Networks:   networks,
		PlaceProxy: placeProxy,
		FetchProxy: sidecar,
		Ecosystems: all,
		MaxLimits:  maxLimits,
		Offering:   o.Dax,
		Docker:     o.Docker,
		StateDir:   o.StateDir,
		// How many runs' output a place keeps, which check_output reads.
		MaxKeptRuns: o.Host.CheckKeptRuns,
		LooksSecret: o.LooksSecret,
		Groups:      o.Host.Groups,
	}
	if sc := serviceConfig(r.Services); sc != nil {
		if err := sc.Check(); err != nil {
			return checkout.DockerOptions{}, agentworkspace.MakeRequest{}, fmt.Errorf("box: profile %q: %w", r.Profile, err)
		}
		opts.Services = sc.Options()
	}
	return opts, req, nil
}

// maxPlaces is the most places the maker's state directory holds at once: every
// box session and workspace of every project on this machine, check runs, and the
// stopped copies nobody brought, which rest for about a day. What bounds the running ones is
// peers_max a session; this bounds what is left behind.
const maxPlaces = 64

// refuseMounts refuses MCP units that mount files: a unit beside a place
// mounts nothing.
func refuseMounts(profile string, units []boxconfig.Settings) error {
	var fields []string
	for _, u := range units {
		if u.Files != (boxconfig.Files{}) {
			fields = append(fields, fmt.Sprintf("units.%s.files (%s)", u.Unit, u.Files))
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return fmt.Errorf(`box: profile %q: %s: a unit mounts nothing now; remove "files" from the unit and give its work to the place's own tools, or run its server as a user server on this machine (mcp_servers in your config) and take the unit out of the profile`, profile, strings.Join(fields, ", "))
}

// checkWorkspace refuses a workspace unit the place maker cannot make. A
// workspace unit always mounts the project read-write, so only a state
// directory, which a place has none of, and any other project mount are refused.
// A build is no refusal: Resolve gives its tag as the image, and Open makes it.
func checkWorkspace(profile string, w boxconfig.Settings) error {
	refuse := func(field, why string) error {
		return fmt.Errorf("box: profile %q: units.%s.%s: %s", profile, w.Unit, field, why)
	}
	switch {
	case w.Image == "":
		return refuse("image", `the workspace unit has no image; give it "image" or "build"`)
	case len(w.Secrets) > 0:
		return refuse("secrets", "a place is given no secrets; move them to an MCP unit of the profile, or to a user server on this machine")
	case len(w.Command) > 0:
		return refuse("command", `a workspace unit runs dax's own tools; remove "command", and give the server an MCP unit of its own`)
	case w.Files.State != "":
		return refuse("files.state", `a place has no state directory; remove "state" from the unit's files and keep what must last in the project`)
	case w.Files.Project != "" && w.Files.Project != boxconfig.FilesRW:
		return refuse(fmt.Sprintf("files.project %q", w.Files.Project), `a place mounts the project read-write; remove "files" from the unit`)
	}
	return nil
}

// egressNetwork is the place's network for w's internet, the networks the
// maker lists for it, and the egress sidecar an allow network goes through.
// Off, and no internet named, is a network with no route out and no sidecar.
func egressNetwork(w boxconfig.Settings, sidecar *container.ProxySidecar) (*agentworkspace.PlaceNetwork, []string, *container.ProxySidecar, error) {
	none := string(container.NetworkNone)
	allow := string(container.NetworkAllow)
	switch w.Rules.Internet {
	case "", boxconfig.InternetOff:
		return &agentworkspace.PlaceNetwork{Mode: none}, []string{none}, nil, nil
	case boxconfig.InternetAllow:
		return &agentworkspace.PlaceNetwork{Mode: allow, Hosts: slices.Clone(w.Rules.Allow)}, []string{none, allow}, sidecar, nil
	case boxconfig.InternetOn:
		return &agentworkspace.PlaceNetwork{Mode: allow, Hosts: []string{"*"}}, []string{none, allow}, sidecar, nil
	}
	return nil, nil, nil, fmt.Errorf("box: the workspace unit's internet %q: want off, on or allow", w.Rules.Internet)
}

// ecosystems are the maker's ecosystems, the shipped ones, and those of the
// project under location, at its root or below it, each with its marker files.
func ecosystems(ctx context.Context, location string) ([]ecosystem.Ecosystem, []agentworkspace.Ecosystem, error) {
	all, err := agentecosystem.Defaults()
	if err != nil {
		return nil, nil, fmt.Errorf("box: ecosystems: %w", err)
	}
	root, err := os.OpenRoot(location)
	if err != nil {
		return nil, nil, fmt.Errorf("box: location %q: %w", location, err)
	}
	defer root.Close()
	// An ended ctx finds none, which must not pass for a location with none.
	found := place.Declared(ctx, root, all)
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("box: ecosystems: %w", err)
	}
	return all, found, nil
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

// parseMemory is a docker memory size in bytes, as boxconfig.ParseSize reads
// it: "" is 0.
func parseMemory(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	n, err := boxconfig.ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("memory %q: want a size as docker takes it (4g, 512m)", s)
	}
	return n, nil
}

// prepare is what a session's place is made or found over, before any place is
// swept, found or made: o planned, the workspace unit's image made ready (its
// progress said through say), the location checked against the home directory
// and the mounts, and the place maker over it. NewServer runs it.
func prepare(ctx context.Context, o Options, say func(string)) (*checkout.DockerMaker, agentworkspace.MakeRequest, error) {
	opts, req, err := Plan(ctx, o)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, err
	}
	images := imagesOf(o, say)
	r, err := o.Host.Resolve(o.Request)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	if err := images.PrepareImage(ctx, r.Workspace.Image, r.Workspace.Build); err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: %w", err)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if err := CheckMounts(o.Location, o.Dax, home); err != nil {
		return nil, agentworkspace.MakeRequest{}, err
	}
	m, err := checkout.NewDocker(opts)
	if err != nil {
		return nil, agentworkspace.MakeRequest{}, fmt.Errorf("box: place maker: %w", err)
	}
	return m, req, nil
}

// imagesOf is what makes o's images ready, with say told of a
// pull or a build when it names no other.
func imagesOf(o Options, say func(string)) *Images {
	images := o.Images
	if images == nil {
		images = &Images{Runner: CLI{}}
	}
	if images.Starting == nil {
		images.Starting = say
	}
	return images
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
			case rp.Held:
				line = fmt.Sprintf("%s: held at %s", rp.Path, head)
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
