package dax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// The agents setting, off, leaves dax-agents out and tells dax-a2a to
// create no peer, which its guide shows; on, both offer side units.
func TestAgentsOffSelectsNoSideUnits(t *testing.T) {
	for _, on := range []bool{true, false} {
		var p program
		exts, err := p.selected(choice{Agents: on, SubagentModel: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if hasExtension(exts, agents.Name) != on {
			t.Errorf("agents %v: dax-agents built %v", on, !on)
		}
		i := slices.IndexFunc(exts, func(e extension.Extension) bool { return e.Name == daxa2a.Name })
		if i < 0 {
			t.Fatalf("agents %v: no dax-a2a", on)
		}
		if got := strings.Contains(exts[i].Instructions, "let peers do the reading"); got != on {
			t.Errorf("agents %v: dax-a2a's guide offers peers %v:\n%s", on, got, exts[i].Instructions)
		}
	}
}

// offered is a model server's adapter that keeps the names of the tools
// of the first request, and answers it.
type offered struct {
	echo.Adapter
	mu    sync.Mutex
	tools []string
}

func (a *offered) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	a.mu.Lock()
	if a.tools == nil {
		for _, t := range req.Tools {
			if f, ok := t.(*openresponses.FunctionTool); ok {
				a.tools = append(a.tools, f.Name)
			}
		}
	}
	a.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// On the command line: with --agents=false the model is offered neither
// peer_create nor fork, and the sub-agent model needs no price under a
// cost limit, since nothing runs on it; with agents on it does.
func TestTheAgentsFlagWithholdsSideUnitsOnTheCommandLine(t *testing.T) {
	home(t)
	t.Chdir(t.TempDir())
	// The main model has a price, the sub-agent model none.
	prices := filepath.Join(t.TempDir(), "prices.json")
	write(t, prices, `{"m":{"input":1,"cached":1,"output":1}}`)
	for _, tc := range []struct {
		name       string
		on, limit  bool
		wantsError string
	}{
		{name: "on", on: true},
		{name: "off"},
		{name: "on, under a cost limit", on: true, limit: true, wantsError: "no price for model s"},
		{name: "off, under a cost limit", limit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &offered{}
			server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
			defer server.Close()
			args := []string{
				"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m", "--subagent-model", "s",
				"--sessions", "", "-p", "hi",
			}
			if !tc.on {
				args = append(args, "--agents=false")
			}
			if tc.limit {
				args = append(args, "--pricing-file", prices, "--max-cost", "100")
			}
			err := run(context.Background(), args, program{name: "dax", version: "test"})
			if tc.wantsError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantsError) {
					t.Fatalf("err = %v, want %q", err, tc.wantsError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(model.tools) == 0 {
				t.Fatal("the model was not asked")
			}
			for _, name := range []string{daxa2a.CreateTool, agents.ForkTool} {
				if slices.Contains(model.tools, name) != tc.on {
					t.Errorf("%s offered %v: %v", name, !tc.on, model.tools)
				}
			}
			if !slices.Contains(model.tools, daxa2a.SendTool) {
				t.Errorf("%s is not offered: %v", daxa2a.SendTool, model.tools)
			}
		})
	}
}
