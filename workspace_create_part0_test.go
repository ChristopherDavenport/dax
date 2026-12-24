package dax

// A made workspace over a box server in process (the fake maker's, no docker): the
// session's own connection makes a place, derives another from it and brings its work,
// as ext/workspaces will. The connections are the session's (extension.Env.Workspaces);
// the calls to the box's lifecycle are the test's own until Part 2 has them.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/policy"
)

// remoteCaller is a boxplace.Caller over a made workspace's connection.
type remoteCaller struct{ r *mcpclient.Remote }

func (c remoteCaller) tool(name string) (agenttool.Tool, bool) {
	for _, tl := range c.r.Tools() {
		if strings.HasSuffix(tl.Name(), "__"+name) {
			return tl, true
		}
	}
	return nil, false
}

func (c remoteCaller) Call(ctx context.Context, call connect.Call) (agenttool.Result, error) {
	tl, ok := c.tool(call.Tool)
	if !ok {
		return agenttool.Result{}, fmt.Errorf("the server has no tool %s", call.Tool)
	}
	return tl.Execute(ctx, call.Call)
}

// run is the text of a call of name, which must succeed.
func (c remoteCaller) run(t *testing.T, ctx context.Context, name, args string) string {
	t.Helper()
	res, err := c.Call(ctx, connect.Call{Tool: name, Call: agenttool.Call{Args: json.RawMessage(args)}})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Output.Text
}

func TestAMadeWorkspaceOverABoxServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m := newPeerFakeMaker(t)
	srv := boxOver(t, m)
	var env extension.Env
	base := t.TempDir()
	s, err := agent.New(ctx, agent.Options{
		Model: "echo", Streamer: &echo.Adapter{}, Dir: base,
		Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{coding.New(0), {Name: "capture", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			env = e
			return nil, nil
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// join makes a workspace of the box server's, its place got by get.
	join := func(name string, get func(context.Context, *boxplace.Lifecycle) (workspace.Made, error)) (workspace.Made, remoteCaller) {
		t.Helper()
		st, ct := sdk.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, st); err != nil {
			t.Fatal(err)
		}
		var caller remoteCaller
		var made workspace.Made
		err := env.Workspaces().Join(ctx, extension.NewWorkspace{
			Name: name, Transport: ct,
			Options: []mcpclient.Option{mcpclient.WithClientOptions(sdk.ClientOptions{
				Capabilities: &sdk.ClientCapabilities{Experimental: handshake.WithAsked(nil, handshake.Asked{Sets: []string{wsbox.PlacesSetID}})},
			})},
			Make: func(ctx context.Context, r *mcpclient.Remote) (string, error) {
				caller = remoteCaller{r}
				var err error
				made, err = get(ctx, boxplace.NewLifecycle(caller))
				return made.ID, err
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if made.Place.Network == nil {
			t.Fatalf("made %+v", made)
		}
		if out := caller.run(t, ctx, "bash", `{"command":"pwd -P"}`); !strings.Contains(out, m.dirOf(made.ID)) {
			t.Fatalf("bash of %s runs in %q", name, out)
		}
		return made, caller
	}
	source, first := join("tests", func(ctx context.Context, l *boxplace.Lifecycle) (workspace.Made, error) {
		made, _, err := l.Make(ctx, workspace.ModeClone, false)
		return made, err
	})
	child, second := join("copy", func(ctx context.Context, l *boxplace.Lifecycle) (workspace.Made, error) {
		return l.Derive(ctx, source.ID)
	})

	// /mcp remove is offered neither, and neither is said to be on this machine.
	if got := addedServers(ctx, s); len(got) != 0 {
		t.Errorf("/mcp remove is offered %+v", got)
	}
	for _, info := range s.Info().MCP {
		if got := placedText(info); got != "in a workspace made in this session" || info.Added != "" || info.Workspace != "" {
			t.Errorf("%s is listed %q: %+v", info.Name, got, info)
		}
		info.State = "ended"
		if got := stateText(info); got != "ended" {
			t.Errorf("an ended one is said %q", got)
		}
	}

	second.run(t, ctx, "bash", `{"command":"echo two > two.txt && git add two.txt && git -c user.name=t -c user.email=t@t commit -qm two"}`)
	ret, err := boxplace.NewLifecycle(second).Return(ctx)
	if err != nil || len(ret.Repos) != 1 || !ret.Repos[0].Held {
		t.Fatalf("return of the derived place: %+v, %v", ret, err)
	}
	if brought, err := boxplace.NewLifecycle(first).Bring(ctx, child.ID, "copy"); err != nil || len(brought.Repos) != 1 {
		t.Fatalf("bring: %+v, %v", brought, err)
	}
	if out := first.run(t, ctx, "bash", `{"command":"git log --format=%s -1 brought/copy/main"}`); !strings.Contains(out, "two") {
		t.Fatalf("the brought branch: %q", out)
	}
	if err := env.Workspaces().Leave("copy"); err != nil {
		t.Fatal(err)
	}

	// The connection takes a held call, which it would not had the options asked of
	// the box replaced the session's.
	tl, ok := first.tool("return")
	if !ok {
		t.Fatal("no return")
	}
	res, err := tl.Execute(agenttool.ContextWithTasks(ctx, &agenttool.LocalTasks{}), agenttool.Call{Args: json.RawMessage(`{}`)})
	if err != nil || res.Task == nil {
		t.Fatalf("return: %+v, %v", res, err)
	}
	select {
	case <-res.Task.Done():
	case <-ctx.Done():
		t.Fatal("the return did not end")
	}
	if err := env.Workspaces().Leave("tests"); err != nil {
		t.Fatal(err)
	}
	if got := s.Info().MCP; len(got) != 0 {
		t.Errorf("left %+v", got)
	}
}
