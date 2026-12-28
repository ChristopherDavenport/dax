package a2a_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/policy"
)

// judged is a session's model whose shadow judge allows what it is asked about.
type judged struct {
	openresponses.Streamer
	saw *judgeSaw
}

// judgeSaw is what each request to a judge added.
type judgeSaw struct {
	mu   sync.Mutex
	sent []string
}

func (j *judgeSaw) all() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.sent)
}

const shadowJudge = "judge"

func (j judged) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if req.Model != shadowJudge {
		return j.Streamer.CreateStream(ctx, req, sink)
	}
	j.saw.mu.Lock()
	j.saw.sent = append(j.saw.sent, req.Input[len(req.Input)-1].(*openresponses.Message).Text())
	j.saw.mu.Unlock()
	return agentSays(req, sink, "A")
}

// inShadow has a session's calls judged, all but those a rule settles, and
// keeps what the judge is sent.
func inShadow(t *testing.T, saw *judgeSaw) func(*agent.Options) {
	root := filepath.Join(t.TempDir(), "judges")
	return func(o *agent.Options) {
		o.Streamer = judged{o.Streamer, saw}
		o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: o.Policy.User}
		o.Extensions = append(o.Extensions, shadow.New(shadow.Options{Root: root, Quick: shadowJudge, Reason: shadowJudge, MaxTokens: 1 << 30, Extensions: o.Extensions}))
	}
}

// What a task's end says of the work its agent had given on is the end's text, which
// a judge is not sent: it reads how the task ended, and takes nothing said there, nor
// what the main agent wrote its agent, for the person's words.
func TestAJudgeReadsThatATaskEndedAndNotWhatItSaid(t *testing.T) {
	t.Parallel()
	for how, outcome := range map[string]string{"failure": "failed", "cancel": "cancelled"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			var saw judgeSaw
			g := givesOn(t, false, inShadow(t, &saw))
			if read := g.end(t, how); !strings.Contains(read, "The work it had given painter") {
				t.Fatalf("the main agent read %q", read)
			}
			g.model.then(map[string][][2]string{"main": {{"bash", `{"command":"touch after"}`}}})
			if _, err := agent.Drive(agentturn.ContextWithTrigger(t.Context(), agent.AtTerminal), g.s, agent.Rules{}, openresponses.UserText("PERSON go on")); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the call to be judged", func() bool { return len(saw.all()) > 0 })
			log := strings.Join(saw.all(), "\n")
			if strings.Contains(log, "The work it had given") {
				t.Errorf("the judge was sent what the end said:\n%s", log)
			}
			if n := strings.Count(log, `{"user":`); n != 1 || !strings.Contains(log, `{"user":"PERSON go on"}`) {
				t.Errorf("%d messages are the person's to the judge, want the one they typed:\n%s", n, log)
			}
			if !strings.Contains(log, `{"ended":"agent_send"`) || !strings.Contains(log, `"outcome":"`+outcome+`"`) {
				t.Errorf("the judge does not read that the task %s:\n%s", outcome, log)
			}
		})
	}
}
