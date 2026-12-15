package boxplace

import (
	"context"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// ServerSettings are the box server's own: its implementation, and what the
// place's offering serves.
type ServerSettings struct {
	Name, Version string            // the server's, e.g. "dax" and dax's version
	Sets          []toolset.Builder // the sets dax execute serves in the place (agent.ServedSets)
	MaxReadBytes  int64
}

// NewServer is the box server that makes a session's places in process: its
// maker is the place maker o plans, its offering is dax execute in the place,
// and the harness calls the server's sweep, make, return and abandon tools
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
// make may choose (o's mode and lifetime), and the offering's argv. It needs no
// docker, so a test can call it with a fake maker.
func serverOptions(m serverMaker, req agentworkspace.MakeRequest, o Options, s ServerSettings) box.Options {
	req.Mode, req.Persistent = "", false
	return box.Options{
		Name:    s.Name,
		Version: s.Version,
		Maker:   m,
		ExecArgv: func(ctx context.Context, id string, argv []string) ([]string, error) {
			return m.ExecArgv(ctx, id, checkout.ExecRequest{Argv: argv, Interactive: true})
		},
		Persistent:   m.Persistent,
		Request:      req,
		Allow:        box.Allow{RW: o.Mode == agentworkspace.ModeRW, Persistent: o.Persistent},
		Offer:        func(made agentworkspace.Made) []string { return serverOfferArgs(made, o.Project) },
		Sets:         s.Sets,
		MaxReadBytes: s.MaxReadBytes,
	}
}
