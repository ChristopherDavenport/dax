package dax

import (
	"context"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentkit"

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
		"bring", "conversation_search", "derived", "memory_forget", "memory_insert", "memory_patch", "memory_read", "memory_save", "memory_search",
		"peer_close", "peer_create", "peer_send", "peers", "read_output", "skill", "task_model",
	}
	if !slices.Equal(given, want) {
		t.Errorf("a peer may be given %q, want %q", given, want)
	}
	t.Logf("refused: %q", refused)
}
