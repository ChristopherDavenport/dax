package boxplace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// ServerSettings are the box server's own: its implementation, and what the
// place's offering serves.
type ServerSettings struct {
	Name, Version string            // the server's, e.g. "dax" and dax's version
	Sets          []toolset.Builder // the sets dax serves in the place (agent.ServedSets)
	MaxReadBytes  int64
}

// NewServer is the box server that makes a session's places in process: its
// maker is the place maker o plans, its offering is dax workspace-mcp serve in
// the place, and the harness calls the server's sweep, make, return and abandon tools
// (Lifecycle). NewServer sweeps and makes nothing.
func NewServer(ctx context.Context, o Options, s ServerSettings) (*box.Server, error) {
	m, req, err := prepare(ctx, o, sayOf(o))
	if err != nil {
		return nil, err
	}
	return box.NewServer(serverOptions(m, req, o, s))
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
		Allow:        box.Allow{RW: o.Mode == agentworkspace.ModeRW, Persistent: o.Persistent},
		Offer:        func(made agentworkspace.Made) []string { return OfferArgs(made, o.Project, s.MaxReadBytes) },
		Sets:         s.Sets,
		MaxReadBytes: s.MaxReadBytes,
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
