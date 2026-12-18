package a2a_test

// A created peer given skill.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/skills"
)

// readingScript is a nestScript that keeps, as the request holds them,
// the call outputs role A's model was given.
type readingScript struct {
	*nestScript

	seen sync.Map
}

func (s *readingScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil && m[1] == "A" {
		for _, it := range sentInput(req) {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok {
				b, err := json.Marshal(o)
				if err != nil {
					return err
				}
				s.seen.Store(string(b), true)
			}
		}
	}
	return s.nestScript.CreateStream(ctx, req, sink)
}

// A created peer given skill reads a skill, and the skill's
// allowed-tools run its calls unasked. The grant is the peer's
// conversation's: the same command in another peer, and in the main
// agent, is still asked about.
func TestASkillAPeerReadsGrantsItsConversationAlone(t *testing.T) {
	model := &readingScript{nestScript: &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["skill","bash"]}`},
			{daxa2a.SendTool, sendTo("ay", "go")},
			{daxa2a.CreateTool, `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["bash"]}`},
			{daxa2a.SendTool, sendTo("bee", "go")},
			{"bash", `{"command":"touch m"}`},
		},
		"A": {{"skill", `{"name":"maker"}`}, {"bash", `{"command":"touch a"}`}},
		"B": {{"bash", `{"command":"touch b"}`}},
	}}}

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
	o := peerOptions(model, agentsession.NewMemoryStore(), dir, userDir)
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
	end, err := agent.Drive(ctx, sess, agent.Rules{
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
	var out []string
	for _, it := range sess.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("outputs: %q; permitted %q; questions %q; notes %q", out, permitted, questions, notes)
	if len(out) != 5 {
		t.Fatalf("outputs %q", out)
	}
	read := false
	model.seen.Range(func(k, _ any) bool {
		read = read || strings.Contains(k.(string), "Touch it.")
		return !read
	})
	if !read {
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
