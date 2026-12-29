// Package boxplace is a box session's place through agentworkspace's checkout
// maker, as workspace-mcp's box server makes it in process: NewServer maps
// the box host's config and a session's request to the box server's own config
// (command.BoxServerOptions), with the profile's MCP units beside the place, and
// checks the place can be made over the project. The harness's client of the box
// is connect.Box.
package boxplace

import (
	"cmp"
	"fmt"
	"strings"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/workspace-mcp/command"
)

// OfferPath is the offering binary's path in a place, where the maker mounts
// Options.Dax.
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
	// LockDir holds the locks of the units' containers and of the maker's
	// places; empty is each one's default. dax's command line leaves it empty,
	// as it must: a dax of before shares those locks with this one only there.
	LockDir string
	// StateDir is where the place maker keeps its places
	// (checkout.DockerOptions.StateDir); empty is the maker's default.
	StateDir string
	// LooksSecret says which ignored files a clone place leaves out
	// (checkout.DockerOptions.LooksSecret); nil leaves out none.
	LooksSecret func(path string) bool
	// Say is told each progress line: what the sweep did, the place made or
	// found, and its notes. nil says nothing.
	Say func(string)
	// Found, when set, is told of a found persistent place whose program is
	// another version, for the error of a make that then fails.
	Found *FoundPlace
}

// serverOptions are what the box server of o and s is made from, but for the units,
// with the profile resolved. It refuses what a place cannot be: an MCP unit that mounts
// files, and a workspace unit with secrets, a command or a state directory. The error
// names the unit, the field and what to do instead.
func serverOptions(o Options, s ServerSettings) (command.BoxServerOptions, boxconfig.Resolved, error) {
	fail := func(err error) (command.BoxServerOptions, boxconfig.Resolved, error) {
		return command.BoxServerOptions{}, boxconfig.Resolved{}, err
	}
	r, err := o.Host.Resolve(o.Request)
	if err != nil {
		return fail(fmt.Errorf("box: %w", err))
	}
	derived, err := EcosystemChecks(r)
	if err != nil {
		return fail(err)
	}
	languages, err := LanguageServers(r)
	if err != nil {
		return fail(err)
	}
	if err := refuseMounts(r.Profile, r.Units); err != nil {
		return fail(err)
	}
	w := r.Workspace
	if err := checkWorkspace(r.Profile, w); err != nil {
		return fail(err)
	}
	limits, err := makeLimits(w.CPUs, w.Memory, w.Pids)
	if err != nil {
		return fail(fmt.Errorf("box: the workspace unit's limits: %w", err))
	}
	ceilings, err := makeLimits(o.Host.Limits.CPUs, o.Host.Limits.Memory, o.Host.Limits.Pids)
	if err != nil {
		return fail(fmt.Errorf("box: the host's limits: %w", err))
	}
	// The session's directory is the project's own: "." is no directory below the
	// location, and the box derives checks only for a place that starts at it.
	workdir := o.Workdir
	if workdir == "." {
		workdir = ""
	}
	c := command.BoxConfig{
		Image:    w.Image,
		Runtime:  cmp.Or(w.Runtime, o.Host.Runtime),
		StateDir: placeStateDir(o),
		LockDir:  o.LockDir,
		Checks:   boxChecks(r.Checks),
		// One list for the machine, which no profile and no session's request has.
		FetchAllow: o.Host.FetchAllow,
		// None is off here, and nil is every ecosystem there.
		EcosystemChecks:    append(command.EcosystemChecks{}, derived...),
		ProjectFile:        r.ProjectFile,
		PeersMax:           r.PeersMax,
		LanguageServers:    languages,
		LanguageServersMax: r.LanguageServersMax,
		CheckKeptRuns:      o.Host.CheckKeptRuns,
		CheckClipBytes:     o.Host.CheckClipBytes,
		Services:           serviceConfig(r.Services),
	}
	c.Limits.CPUs, c.Limits.MemoryBytes, c.Limits.PIDs = limits.CPUs, limits.MemoryBytes, limits.PIDs
	c.Allow.RW, c.Allow.Persistent, c.Allow.Groups = o.Mode == agentworkspace.ModeRW, o.Persistent, o.Host.Groups
	c.Network.Internet, c.Network.Allow = w.Rules.Internet, w.Rules.Allow
	return command.BoxServerOptions{
		Config:      c,
		Dir:         o.Location,
		Workdir:     workdir,
		MaxRead:     s.MaxReadBytes,
		MaxLimits:   ceilings,
		MaxPlaces:   maxPlaces,
		LooksSecret: o.LooksSecret,
		Self:        o.Dax,
		Found: func(made agentworkspace.Made, out string, err error) error {
			return checkOffering(o, s, made, out, err)
		},
		Say: func(line string) { sayOf(o)("box: " + line) },
		Warn: func(line string) {
			if s.Warn != nil {
				s.Warn("box: " + line)
			}
		},
	}, r, nil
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
