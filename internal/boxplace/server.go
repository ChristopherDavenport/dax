package boxplace

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/command"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// ServerSettings are the box server's own: its implementation, and what the
// place's offering serves.
type ServerSettings struct {
	Name, Version string            // the program's, e.g. "dax" and dax's version
	Sets          []toolset.Builder // the sets dax serves in the place (agent.ServedSets)
	MaxReadBytes  int64
	// Warn is told what the sweep of dead units' containers removed and what
	// failed, and the full words of an error a result refers to, at any time until
	// CloseUnits returns. nil says nothing.
	Warn func(string)
}

// Server is a session's box server, and what runs beside its place: the MCP
// units, and the sweep of dead units' containers.
type Server struct {
	*command.BoxServer
	// stateDir is where the place maker keeps its records (PlaceMode).
	stateDir string

	mu sync.Mutex
	// failed is why the last start of a unit failed, by name, until it is
	// asked for (StartFailure).
	failed map[string]error
}

// NewServer is the box server that makes a session's places in process: its
// offering is dax workspace-mcp serve in the place, and the harness calls the server's
// sweep, make, return and abandon tools (connect.Box). The profile's MCP units run beside
// the place, each started when a session asks for it. The images are made ready first
// (their progress said through o.Say). NewServer makes no place and starts no unit.
func NewServer(ctx context.Context, o Options, s ServerSettings) (*Server, error) {
	b, r, err := serverOptions(o, s)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	if err := CheckMounts(o.Location, o.Dax, resolved(home)); err != nil {
		return nil, err
	}
	images := imagesOf(o, sayOf(o))
	if err := images.PrepareImage(ctx, r.Workspace.Image, r.Workspace.Build); err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	if len(r.Units) > 0 {
		if b.Units, b.UnitProxyImage, err = newUnits(ctx, o, r.Units, r.Workspace.Image, images); err != nil {
			return nil, err
		}
	}
	srv := &Server{stateDir: b.Config.StateDir, failed: map[string]error{}}
	b.OnStartError = func(name string, err error) {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.failed[name] = err
	}
	c := command.Options{Name: s.Name, Version: s.Version, Self: []string{Word}, Docker: o.Docker,
		Sets: func(agentworkspace.Workspace, *tools.Files) ([]toolset.Builder, error) { return s.Sets, nil }}
	if srv.BoxServer, err = c.NewBoxServer(ctx, b); err != nil {
		return nil, fmt.Errorf("box: profile %q: %w", r.Profile, err)
	}
	return srv, nil
}

// StartFailure takes why the last start of the unit called name failed, nil
// when it did not: the server's answer to a client carries no cause of one, and
// the caller serves in process, so it can ask. No secret's value is in it.
func (s *Server) StartFailure(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.failed[name]
	delete(s.failed, name)
	return err
}

// checkOffering is told what the offering of made, a found persistent place, said
// when it was asked for its version. A place keeps the binary of the dax that made it mounted, so after
// an upgrade a persistent place may still hold one with no workspace-mcp
// command, which is refused, saying how to end it. One that has the command
// and names another version than s's is taken, since most upgrades change no
// tool: the person is told one line, that it runs that version's tools and
// safety checks, and it is noted in o.Found, by which a make that then fails
// is explained. Two builds from working trees both say 0.1.0-dev, so neither
// appears between them. Any other failure is left to the offering's start,
// which reports it.
func checkOffering(o Options, s ServerSettings, made agentworkspace.Made, out string, err error) error {
	o.Found.set("", "", "", "", "")
	if err != nil {
		if strings.Contains(out, fmt.Sprintf("unknown command %q", Word)) {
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
