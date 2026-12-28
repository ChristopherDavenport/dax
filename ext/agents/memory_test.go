package agents_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
)

// The peers read the session's memory: the block as the kit renders it
// for the main agent, recorded in the peer's session as memory parts
// carrying their trust, and memory_search over the same scopes, by
// default and when a peer is given it beside the tools that look;
// neither peer is offered a memory writer (#158).
func TestTheSubagentsReadTheSessionsMemory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	calls := peerCalls("looker", "look up how we wrap errors", map[string]any{"tools": []string{"read", "glob", "grep", "ls", "bash", "memory_search"}})
	model := &childModels{parent: scripted{calls: append(calls, peerCalls("worker", "wrap the errors", nil)...)}}
	o := options(t, model)
	memDir := filepath.Join(o.UserDir, "memory")
	store, err := filestore.Open(memDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, agentmemory.Entry{Scope: "user", Name: "error-style", Content: "Wrap errors with %w and a lower-case message.",
		Meta: map[string]string{agentmemory.MetaDescription: "how errors are wrapped"}}); err != nil {
		t.Fatal(err)
	}
	sub := agents.Options{Model: "echo"}
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: sub}), memory.New(memDir)}
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	parent := s.ID()
	if _, err := prompt(ctx, s, "go", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.looking) == 0 || len(model.working) == 0 {
		t.Fatalf("the investigation asked %d times, the other peer %d", len(model.looking), len(model.working))
	}
	if got := requestTools(model.looking[0]); got != "read,glob,grep,ls,bash,tasks,task_output,task_cancel,agent_send,memory_search" {
		t.Errorf("the investigation's tools %s", got)
	}
	for name, req := range map[string]string{"the investigation": model.looking[0].Instructions, "the other peer": model.working[0].Instructions} {
		if !strings.Contains(req, "Wrap errors with %w") {
			t.Errorf("%s was not shown the memory saved before it started:\n%s", name, req)
		}
	}
	for name, tools := range map[string]string{"the investigation": requestTools(model.looking[0]), "the other peer": requestTools(model.working[0])} {
		if !strings.Contains(","+tools+",", ",memory_search,") {
			t.Errorf("%s's tools %s lack memory_search", name, tools)
		}
		for _, w := range agentmemory.WriteTools() {
			if strings.Contains(","+tools+",", ","+w+",") {
				t.Errorf("%s is offered %s: %s", name, w, tools)
			}
		}
	}
	// Each child's session records the entry as a memory part with its
	// trust, not as text of the product prompt.
	sums, err := agent.List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	children := 0
	for _, sum := range sums {
		if sum.Header.ParentSession != parent {
			continue
		}
		children++
		path, err := agent.Project(ctx, o.Root, sum.Header.ID, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		text := string(data)
		id := agentmemory.PartID("user", "error-style")
		i := strings.Index(text, `"id":"`+id+`"`)
		if i < 0 {
			t.Errorf("child session %s records no part %s:\n%s", sum.Header.ID, id, text)
			continue
		}
		end := strings.Index(text[i:], "}}")
		if end < 0 || !strings.Contains(text[i:i+end], `"untrusted"`) {
			t.Errorf("child session %s records the memory part without its trust: %s", sum.Header.ID, text[i:])
		}
	}
	if children != 2 {
		t.Errorf("%d child sessions, want the investigation's and the other peer's", children)
	}
}

// An agent given one of the tools that write the memory has that one, over the
// session's scopes, and is asked about its write as the main agent is.
func TestAnAgentGivenAMemoryWriterHasThatOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &briefed{parent: scripted{calls: peerCalls("keeper", "keep it", map[string]any{"tools": []string{"read", "memory_save"}})}}
	o := options(t, model)
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "echo"}}), memory.New(filepath.Join(o.UserDir, "memory"))}
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(ctx, s, "go", nil); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the agent was asked nothing")
	}
	if got := requestTools(model.childReqs[0]); got != "read,tasks,task_output,task_cancel,agent_send,memory_save" {
		t.Errorf("the agent's tools are %s", got)
	}
}
