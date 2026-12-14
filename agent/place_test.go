package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/place"
)

// placeOpened is a session whose executor is served from a fresh directory
// behind a box host that answers raw (empty: no box, and a plain executor),
// with the box offering serve, so that the server serves what serve says.
func placeOpened(t *testing.T, raw string, serve offer.ServeOptions) *Session {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	local, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	ws, err := workspace.Offer(local, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := newRemoteBoxServed(t, dir, ws, serve)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := b.srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	var tr mcp.Transport = ct
	if raw != "" {
		tr = boxHostAnswer{Transport: ct, box: json.RawMessage(raw)}
	}
	ex, err := connectExecutor(ctx, dialOnce(tr), connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	s, err := New(ctx, remoteOptions(t, &scripted{}, ex))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// The session's place over an executor: the box's made place for its
// workspace unit, merged with what the executor serves as place.go says.
// The executor's made members never fill the session's, and a box place
// that is refused, or none, leaves the session's made part empty.
func TestTheSessionPlaceOverAnExecutor(t *testing.T) {
	const boxed = `{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[{"path":"/work","access":"rw","role":"project"}]}}`
	// An allow network names no host, which Validate refuses.
	const refused = `{"network":{"source":"made","mode":"allow"}}`
	unit := func(place string) string {
		return `{"profile":"default","units":[{"name":"workspace","kind":"workspace","guard":"on: .git read-only","place":` + place + `}]}`
	}
	serve := offer.ServeOptions{Name: "dax", Version: "box", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"},
		// A made limit the executor serves: the session keeps none of it.
		Place: &workspace.Place{Limits: &workspace.Limits{Source: workspace.SourceMade, CPUs: 2}}}
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"the box's made place, and none of the executor's", unit(boxed),
			`{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[{"path":"/work","access":"rw","role":"project"}]}}`},
		{"a refused box place leaves none", unit(refused), `{}`},
		{"a box with no place for its workspace leaves none", `{"profile":"default","units":[{"name":"workspace","kind":"workspace","guard":"on: .git read-only"}]}`, `{}`},
		{"no box: the executor's made place leaves none", "", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := placeOpened(t, tc.raw, serve)
			got, err := json.Marshal(s.place)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("the session's place is %s, want %s", got, tc.want)
			}
		})
	}
}

// A local directory's place: no isolation, the host's network, the
// directory as its one read-write project mount, and the ecosystems the
// directory declares (its go.mod), with no toolchain observed.
func TestTheSessionPlaceOfALocalDirectory(t *testing.T) {
	o := options(t, &echo.Adapter{})
	write(t, filepath.Join(o.Dir, "go.mod"), "module example.com/x\n\ngo 1.26\n")
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := s.place
	if err := p.Validate(); err != nil {
		t.Fatalf("the place does not validate: %v", err)
	}
	if p.Isolation == nil || p.Isolation.Source != workspace.SourceMade || p.Isolation.Runtime != workspace.RuntimeNone {
		t.Errorf("isolation %+v, want made none", p.Isolation)
	}
	if p.Network == nil || p.Network.Source != workspace.SourceMade || p.Network.Mode != workspace.NetworkHost {
		t.Errorf("network %+v, want made host", p.Network)
	}
	want := workspace.Mount{Path: o.Dir, Access: workspace.AccessRW, Role: workspace.RoleProject}
	if p.Files == nil || len(p.Files.Mounts) != 1 || p.Files.Mounts[0] != want {
		t.Errorf("files %+v, want the one mount %+v", p.Files, want)
	}
	var goDeclared bool
	for _, e := range p.Ecosystems {
		if e.Name == "go" && e.Source == workspace.SourceDeclared {
			goDeclared = true
		}
	}
	if !goDeclared {
		t.Errorf("ecosystems %+v, want the declared go one", p.Ecosystems)
	}
	if len(p.Toolchains) != 0 {
		t.Errorf("toolchains %+v, want none: nothing is probed", p.Toolchains)
	}
}

// The system prompt states the session's place after its working
// directory, as its own paragraph, rendered as the place package renders
// it; a session with no place states none.
func TestTheSystemPromptStatesThePlace(t *testing.T) {
	o := options(t, &echo.Adapter{})
	write(t, filepath.Join(o.Dir, "go.mod"), "module example.com/x\n\ngo 1.26\n")
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rendered := place.Render(s.place)
	if rendered == "" {
		t.Fatal("a local session's place renders empty")
	}
	if got, want := s.systemPrompt(), "Current working directory: "+o.Dir+"\n\n"+rendered; !strings.HasSuffix(got, want) {
		t.Errorf("the prompt does not end with the working directory and then the place:\n%s", got)
	}

	bare := &Session{opts: o, ws: s.ws}
	if got := bare.systemPrompt(); strings.Contains(got, "Isolation") || !strings.HasSuffix(got, "Current working directory: "+o.Dir) {
		t.Errorf("a session with no place states one:\n%s", got)
	}
}
