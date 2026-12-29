package boxplace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// ServerSettings are the box server's own: its implementation, and what the
// place's offering serves.
type ServerSettings struct {
	Name, Version string            // the server's, e.g. "dax" and dax's version
	Sets          []toolset.Builder // the sets dax serves in the place (agent.ServedSets)
	MaxReadBytes  int64
	// Warn is told a line that names an older dax's box host's containers,
	// and one of what the sweep of dead units' containers removed and of what
	// failed, at any time until CloseUnits returns. nil says nothing.
	Warn func(string)
}

// Server is a session's box server, and what runs beside its place: the MCP
// units, and the sweep of dead units' containers.
type Server struct {
	*box.Server
	units *units // nil with none
	// stateDir is where the place maker keeps its records (PlaceMode).
	stateDir string

	stopSweep context.CancelFunc
	swept     chan struct{}
	once      sync.Once
}

// NewServer is the box server that makes a session's places in process: its
// maker is the place maker o plans, its offering is dax workspace-mcp serve in
// the place, and the harness calls the server's sweep, make, return and abandon tools
// (Lifecycle). The profile's MCP units run beside the place, each started when
// a session asks for it. NewServer makes no place and starts no unit; in the
// background, bounded and until CloseUnits, it names what an older dax's box
// host left and sweeps what dead units left.
func NewServer(ctx context.Context, o Options, s ServerSettings) (*Server, error) {
	m, req, err := prepare(ctx, o, sayOf(o))
	if err != nil {
		return nil, err
	}
	r, err := o.Host.Resolve(o.Request)
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	opts := serverOptions(m, req, o, s)
	srv := &Server{swept: make(chan struct{}), stateDir: placeStateDir(o)}
	if len(r.Units) > 0 {
		if srv.units, err = newUnits(ctx, o, r.Units, r.Workspace.Image, s.Name, imagesOf(o, sayOf(o))); err != nil {
			return nil, err
		}
		// Set only with units: a nil pointer in the interface would offer
		// servers.
		opts.Units = srv.units
	}
	if srv.Server, err = box.NewServer(opts); err != nil {
		if srv.units != nil {
			err = errors.Join(err, srv.units.Close())
		}
		return nil, err
	}
	sctx, cancel := context.WithCancel(ctx)
	srv.stopSweep = cancel
	warn := s.Warn
	if warn == nil {
		warn = func(string) {}
	}
	go func() {
		defer close(srv.swept)
		oldHost(sctx, o, warn)
		sweep(sctx, o, s.Name, warn)
	}()
	return srv, nil
}

// StartFailure takes why the last start of the unit called name failed, nil
// when it did not: the server's answer to a client carries no cause of one, and
// the caller serves in process, so it can ask. No secret's value is in it.
func (s *Server) StartFailure(name string) error {
	if s.units == nil {
		return nil
	}
	return s.units.failure(name)
}

// CloseUnits cuts the sweep short and ends the units' processes and their
// containers. It is called before Close, and before the session's connection
// is closed: a session's end waits for a start in flight, which this cancels.
// A second call does nothing.
func (s *Server) CloseUnits() (err error) {
	s.once.Do(func() {
		s.stopSweep()
		<-s.swept
		if s.units != nil {
			err = s.units.Close()
		}
	})
	return err
}

// Close closes the units (CloseUnits) and then the box server.
func (s *Server) Close() error {
	return errors.Join(s.CloseUnits(), s.Server.Close())
}

// serverMaker is the part of the place maker a box server uses: the maker's
// methods, and the two lookups the box calls on it.
type serverMaker interface {
	agentworkspace.Maker
	ExecArgv(ctx context.Context, id string, req checkout.ExecRequest) ([]string, error)
	Persistent(ctx context.Context, location string) (agentworkspace.Made, bool, error)
}

// serverOptions is the box server's options over m: the request every make
// starts from (req, with the mode and persistence left to the make), what a
// make may choose (o's mode and lifetime), and the offering's argv. A found
// persistent place is taken only if its offering runs those words, and its
// version is noted when it is another one (checkOffering). It needs no docker, so a test can call it with a fake
// maker.
func serverOptions(m serverMaker, req agentworkspace.MakeRequest, o Options, s ServerSettings) box.Options {
	req.Mode, req.Persistent = "", false
	// The checks are the profile's over the host's; a config that does not
	// resolve was refused before, by prepare.
	var checks map[string]box.Check
	var lang box.Language
	var eco box.EcosystemChecks
	var svc box.Services
	var projectFileOff bool
	peersMax := cmp.Or(o.Host.PeersMax, boxconfig.DefaultPeersMax)
	if r, err := o.Host.Resolve(o.Request); err == nil {
		checks = boxChecks(r.Checks)
		if names, err := LanguageServers(r); err == nil {
			lang = box.Language{Servers: names, Max: r.LanguageServersMax}
		}
		peersMax = r.PeersMax
		if sc := serviceConfig(r.Services); sc != nil {
			// The compose file is the person's: read at the project's committed HEAD
			// (clone) or from outside it, and refused inside in rw mode, by the reader.
			// With no file the images alone are given and the project's root
			// workspace.md may name the file (box.Services.Project); the library
			// decides which wins, and the project's reader is given unless
			// project_file is off.
			svc = box.Services{Caps: sc.Caps()}
			if sc.File != "" {
				svc.Read = sc.Reader(o.Location)
			}
			if r.ProjectFile != boxconfig.ProjectFileOff {
				svc.Project = sc.ProjectReader(o.Location)
			}
		}
		projectFileOff = r.ProjectFile == boxconfig.ProjectFileOff
		if names, err := EcosystemChecks(r); err == nil {
			eco = box.EcosystemChecks{Enabled: names}
		}
	}
	// Options.Language is applied whole by the box server: it adds the language
	// set to what it relays and the flags to the place's program's argv.
	return box.Options{
		Name:    s.Name,
		Version: s.Version,
		Maker:   m,
		ExecArgv: func(ctx context.Context, id string, argv []string) ([]string, error) {
			return m.ExecArgv(ctx, id, checkout.ExecRequest{Argv: argv, Interactive: true})
		},
		Persistent: func(ctx context.Context, location string) (agentworkspace.Made, bool, error) {
			made, found, err := m.Persistent(ctx, location)
			if err != nil || !found {
				return made, found, err
			}
			o.Found.set("", "", "", "", "")
			if err := checkOffering(ctx, m, o, s, made); err != nil {
				return agentworkspace.Made{}, false, err
			}
			return made, true, nil
		},
		Request:      req,
		Allow:        box.Allow{RW: o.Mode == agentworkspace.ModeRW, Persistent: o.Persistent, Groups: o.Host.Groups},
		Offer:        func(made agentworkspace.Made) []string { return OfferArgs(made, o.Project, s.MaxReadBytes) },
		Sets:         s.Sets,
		MaxReadBytes: s.MaxReadBytes,
		// The check set is offered when the maker can run plans and name
		// trees (the place maker can) and there is a check; the maker's own
		// number of kept runs is read back by the box.
		Checks:     checks,
		ClipBytes:  o.Host.CheckClipBytes,
		MaxDerived: peersMax,
		// Where the box keeps what it knows of a place across processes: its checks
		// and project file (the maker's own state directory, as workspace-mcp's box
		// command does).
		StateDir: placeStateDir(o),
		// A record of a place the maker no longer has is pruned.
		PlaceExists: placeDirExists(placeStateDir(o)),
		// The checks the project has, derived at make; a configured check of the same
		// name replaces one.
		EcosystemChecks: eco,
		// Containers beside the place (a database), with no route out.
		Services: svc,
		// The project's own workspace.md (project_file off turns it off).
		ProjectFileOff: projectFileOff,
		// The config is the consent for the servers the place's own program
		// runs inside the container; in an rw box a start still asks the
		// person, through dax-language's rules.
		Language: lang,
		OnError:  checkError(sayOf(o)),
	}
}

// probeTimeout bounds asking a found place's offering what it can run.
const probeTimeout = 30 * time.Second

// checkOffering asks the offering of made, a found persistent place, for its
// version. A place keeps the binary of the dax that made it mounted, so after
// an upgrade a persistent place may still hold one with no workspace-mcp
// command, which is refused, saying how to end it. One that has the command
// and names another version than s's is taken, since most upgrades change no
// tool: the person is told one line, that it runs that version's tools and
// safety checks, and it is noted in o.Found, by which a make that then fails
// is explained. Two builds from working trees both say 0.1.0-dev, so neither
// appears between them. Any other failure is left to the offering's start,
// which reports it.
func checkOffering(ctx context.Context, m serverMaker, o Options, s ServerSettings, made agentworkspace.Made) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	argv, err := m.ExecArgv(ctx, made.ID, checkout.ExecRequest{Argv: []string{OfferPath, Word, "version"}})
	if err != nil {
		return nil
	}
	run := o.Run
	if run == nil {
		run = runCommand
	}
	out, err := run(ctx, argv)
	if err != nil {
		if strings.Contains(string(out), fmt.Sprintf("unknown command %q", Word)) {
			return anotherDax(s.Name, made.ID, made.Descriptor.Instance, "", o.Mode, nil)
		}
		return nil
	}
	if v, ok := offeredVersion(out); ok && v != s.Version {
		if !versionWord.MatchString(v) {
			v = "of another version"
		}
		sayOf(o)(fmt.Sprintf("box: the persistent place %s was made by %s %s and runs its tools and their safety checks, not this %s's: return or abandon it (/return or /abandon) and make a new one to get these", made.ID, s.Name, v, s.Name))
		o.Found.set(s.Name, made.ID, made.Descriptor.Instance, v, o.Mode)
	}
	return nil
}

// runCommand runs argv and answers its standard output and error.
func runCommand(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("box: no command line")
	}
	return exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
}
