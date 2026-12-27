package a2a_test

// A created peer given skill.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/skills"
)

// A created peer given skill reads a skill, and the skill's
// allowed-tools run its calls unasked. The grant is the peer's
// conversation's: the same command in another peer, and in the main
// agent, is still asked about.
func TestASkillAPeerReadsGrantsItsConversationAlone(t *testing.T) {
	model := script(map[string][][2]string{
		"main": {
			makesWith("ay", "A", "skill", "bash"), sendAgent("ay", "go"),
			makesWith("bee", "B", "bash"), sendAgent("bee", "go"),
			{"bash", `{"command":"touch m"}`},
		},
		"A": {{"skill", `{"name":"maker"}`}, {"bash", `{"command":"touch a"}`}},
		"B": {{"bash", `{"command":"touch b"}`}},
	})

	// A skill's text comes as a part of the output, so it is looked for in the
	// request as it is sent.
	var read atomic.Bool
	reading := modelFunc(func(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
		if strings.Contains(req.Instructions, "ROLE-A") {
			b, err := json.Marshal(req.Input)
			if err != nil {
				return err
			}
			read.CompareAndSwap(false, strings.Contains(string(b), "Touch it."))
		}
		return model.CreateStream(ctx, req, sink)
	})

	dir, userDir := t.TempDir(), t.TempDir()
	skill := filepath.Join(userDir, "skills", "maker", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\nname: maker\ndescription: How to make a file.\nallowed-tools: Bash(touch:*)\n---\nTouch it.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var notes, permitted, questions []string
	o := peerOptions(reading, agentsession.NewMemoryStore(), dir, userDir)
	o.Extensions = append(o.Extensions, skills.New(skills.Options{Trust: true}))
	o.Log = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(format, "%s") && len(args) == 1 {
			if s, ok := args[0].(string); ok {
				notes = append(notes, s)
			}
		}
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{
		Permit: func(c *openresponses.FunctionCall, _ string) agent.PermitAnswer {
			mu.Lock()
			defer mu.Unlock()
			permitted = append(permitted, c.Name+" "+c.Arguments)
			return agent.PermitAnswer{}
		},
		Reply: func(q agentturn.Question) agenttool.Answer {
			mu.Lock()
			defer mu.Unlock()
			questions = append(questions, q.Elicitation.Message)
			return agenttool.Answer{Action: agenttool.ActionDecline, Note: "no"}
		},
	}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	// The main agent's asked call ends a run, so end holds only what
	// followed it: the outputs are the transcript's.
	out := cameOf(sess)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("outputs: %q; permitted %q; questions %q; notes %q", out, permitted, questions, notes)
	if len(out) != 5 {
		t.Fatalf("outputs %q", out)
	}
	if !read.Load() {
		t.Errorf("the peer's model was not given the skill it read")
	}
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, "[skill maker: granted [") }) {
		t.Errorf("no grant of the skill was reported: %q", notes)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); err != nil {
		t.Errorf("the call the skill grants the peer did not run: %v", err)
	}
	if len(questions) != 1 || !strings.Contains(questions[0], "bee") {
		t.Errorf("questions %q, want one, about bee's call, and none about ay's", questions)
	}
	if len(permitted) != 1 || !strings.Contains(permitted[0], "touch m") {
		t.Errorf("the main agent's calls asked about: %q, want its touch m", permitted)
	}
	for _, f := range []string{"b", "m"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("touch %s ran under the peer's grant", f)
		}
	}
}
