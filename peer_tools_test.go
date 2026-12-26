package dax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
)

// What a created peer may be given of the names dax's extensions own: the
// tools they add through the kit, and the names their rules use. A name
// dax newly owns is refused to a peer until it is added here on purpose.
// (task_model is no tool: it is listed so that naming it reads as naming
// any other name that is not one.)
func TestWhatACreatedPeerMayBeGiven(t *testing.T) {
	var p program
	exts, err := p.selected(choice{
		Agents: true, SubagentModel: "m", Skills: true, MemoryDir: t.TempDir(),
		ExecutorSession: true, LanguageServers: []string{"go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var owned, refused []string
	for _, e := range exts {
		owned = append(owned, e.Owns...)
	}
	probe := extension.Extension{Name: "test-probe", Kit: func(env extension.Env) ([]agentkit.Option, error) {
		refused = env.PeerRefused()
		return nil, nil
	}}
	s, err := agent.New(context.Background(), agent.Options{
		Model: "echo", Streamer: &offered{}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Extensions: append(exts, probe),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	var given []string
	for _, n := range owned {
		if !slices.Contains(refused, n) {
			given = append(given, n)
		}
	}
	slices.Sort(given)
	want := []string{
		"agent_cancel", "agent_read", "agent_send", "agents", "conversation_search", "memory_forget", "memory_insert", "memory_patch", "memory_read", "memory_save", "memory_search",
		"peer_close", "peer_create", "peer_send", "peers", "read_output", "skill", "task_model",
	}
	if !slices.Equal(given, want) {
		t.Errorf("a peer may be given %q, want %q", given, want)
	}
	t.Logf("refused: %q", refused)
}

// toolLister is a model that answers at once and keeps the names of the tools its
// first request offered.
type toolLister struct {
	echo.Adapter
	mu    sync.Mutex
	names []string
}

func (m *toolLister) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	if m.names == nil {
		for _, tl := range req.Tools {
			if f, ok := tl.(*openresponses.FunctionTool); ok {
				m.names = append(m.names, f.Name)
			}
		}
	}
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("ok"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// peer_create is offered only when the session has a sub-agent model: a run with --model
// alone offers peers and send but not create, so a run that means to create peers (a docker
// test of created peers) names --subagent-model.
func TestPeerCreateNeedsASubagentModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"a model alone", nil, false},
		{"with a sub-agent model", []string{"--subagent-model", "m"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home(t)
			here, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(here)
			model := &toolLister{}
			server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
			defer server.Close()
			args := append([]string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
				"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "bypassPermissions"}, tc.args...)
			if err := run(context.Background(), append(args, "-p", "hi"), program{name: "dax", version: "test"}); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			names := model.names
			model.mu.Unlock()
			if got := slices.Contains(names, "peer_create"); got != tc.want {
				t.Errorf("peer_create offered: %v, want %v (tools %v)", got, tc.want, names)
			}
		})
	}
}
