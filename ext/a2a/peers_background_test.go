package a2a_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
	protocol "github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// slowly echoes after a moment, so a message is still working when peers is
// called.
type slowly struct{ echoing }

func (s slowly) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	// It names its task first: an agent whose first word is its answer is
	// answered in the call.
	if err := q.Write(ctx, protocol.NewStatusUpdateEvent(reqCtx, protocol.TaskStateWorking, nil)); err != nil {
		return err
	}
	select {
	case <-time.After(1500 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.echoing.Execute(ctx, reqCtx, q)
}

// recordText is every entry of the session id, marshalled, one a line.
func recordText(t *testing.T, store agentsession.Store, id string) string {
	t.Helper()
	s, err := store.Open(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range s.Entries() {
		m, _ := agentsession.MarshalEntry(e)
		b.Write(m)
		b.WriteString("\n")
	}
	return b.String()
}

// A message to a configured peer and to a created one alike: the call returns
// a task at once, peers shows the conversation working, and the answer is the
// call's late result in the shape every background call of dax's has. The
// background argument peer_send had is ignored, by the policy's claim of the
// call as by the tool.
func TestAMessageToEitherKindOfPeerIsATask(t *testing.T) {
	up := serve(t, slowly{})
	for _, peer := range []string{"painter", "scout"} {
		t.Run(peer, func(t *testing.T) {
			model := &peerScript{calls: [][2]string{
				{a2a.CreateTool, `{"name":"scout","description":"looks things up","instructions":"You are the ` + peerMarker + ` scout."}`},
				{a2a.SendTool, `{"peer":"` + peer + `","input":"look","background":true}`},
				{a2a.ListTool, `{}`},
			}}
			store := agentsession.NewMemoryStore()
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(), Store: store,
				Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}},
				Extensions: []extension.Extension{coding.New(0), a2a.New(a2a.Options{Subagent: scriptedSub,
					Remotes: []a2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			got := outputs(end)
			// The peer's answer may already be the call's second output.
			if len(got) < 3 || len(got) > 4 {
				t.Fatalf("outputs %q", got)
			}
			t.Logf("started: %s", got[1])
			want := fmt.Sprintf("The message to the peer %s, conversation main is running as task ", peer)
			if !strings.HasPrefix(got[1], want) || !strings.HasSuffix(got[1], "A message you send to this conversation meanwhile is delivered into the work.") {
				t.Errorf("peer_send = %q, want it to start %q", got[1], want)
			}
			if peer == "painter" && !strings.Contains(got[2], "conversation main: working since") {
				t.Errorf("peers says %q, want the conversation working", got[2])
			}
			if err := s.Agent().WaitForTasks(ctx); err != nil {
				t.Fatal(err)
			}
			rec := recordText(t, store, s.ID())
			// The record holds the true late output, marked late, with the
			// peer's answer as it is: no header of dax's in it.
			i := strings.Index(rec, `"openresponses-experimental.late"`)
			if i < 0 {
				t.Fatalf("the record holds no late output:\n%.400s", rec)
			}
			if strings.Contains(rec, "[Background ") {
				t.Errorf("the record holds a header of dax's")
			}
			t.Logf("late output: %.300s", rec[i:])
			answer := "echo: look"
			if peer == "scout" {
				answer = "peer saw 1 user messages: [look]"
			}
			if !strings.Contains(rec, `"output":"`+answer) {
				t.Errorf("the late output does not hold the peer's answer %q", answer)
			}
		})
	}
}

// peer_create's limits and its answer.
func TestPeerCreateRefusesPastItsLimits(t *testing.T) {
	long := strings.Repeat("x", 201)
	big := strings.Repeat("y", 32<<10+1)
	model := &peerScript{calls: [][2]string{
		{a2a.CreateTool, `{"name":"a","description":" "}`},
		{a2a.CreateTool, `{"name":"a","description":"one\ntwo"}`},
		{a2a.CreateTool, `{"name":"a","description":"` + long + `"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","instructions":"` + big + `"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","Model":"main"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","model":"some-other-model"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok"}`},
	}}
	s, err := agent.New(t.Context(), peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// The model question is answered no: the call that asked is denied,
	// and the run goes on to the next call.
	var asked []string
	if _, err := agent.Drive(t.Context(), s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		asked = append(asked, reason)
		return agent.PermitAnswer{}
	}}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// A denied question ends the run it was asked in, and Drive goes on
	// in another, so the outputs are read from the whole transcript.
	var got []string
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			got = append(got, o.Output.Text)
		}
	}
	if len(got) != 7 {
		t.Fatalf("outputs %q", got)
	}
	t.Logf("asked: %q", asked)
	if len(asked) != 1 || !strings.Contains(asked[0], "run a peer on model some-other-model") {
		t.Errorf("asked %q, want the one question about the model no rule allows", asked)
	}
	for i, want := range []string{
		"description: say in a line what the peer is for",
		"description: one line; put the rest in instructions",
		"description: 201 bytes, at most 200",
		"instructions: 32769 bytes, at most 32768",
		`argument "Model" is "model" in another case`,
		"the user denied this call",
		"It also has tasks, task_output and task_cancel for its own background work.",
	} {
		t.Logf("output %d: %.300s", i, got[i])
		if !strings.Contains(got[i], want) {
			t.Errorf("output %d = %.300q, want %q in it", i, got[i], want)
		}
	}
}

// A rule naming a configured peer's tool of before v0.0.71 is told of
// at the start, once a rule, whatever its layer. Only a bare name can be
// such a rule: the per-peer tools had no matcher, so a rule with a
// specifier, painter(*), failed the session's start then as now.
func TestAStaleRuleOfAConfiguredPeerIsLogged(t *testing.T) {
	up := serve(t, echoing{})
	var mu sync.Mutex
	var logged []string
	_, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: &peerScript{}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask",
			UserPath: "/home/u/.dax/config.json", User: policy.Rules{Allow: []string{"painter", "peer(painter)", "painterly"}},
			ProjectPath: "/work/.dax/config.json", Project: policy.Rules{Deny: []string{"painter"}}},
		Extensions: []extension.Extension{a2a.New(a2a.Options{Subagent: scriptedSub, Remotes: []a2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})},
		Log: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			logged = append(logged, fmt.Sprintf(format, args...))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var stale []string
	for _, l := range logged {
		if strings.Contains(l, "before v0.0.71") {
			t.Logf("logged: %s", l)
			stale = append(stale, l)
		}
	}
	want := []string{
		`[allow rule "painter" (user, /home/u/.dax/config.json) names the tool the peer painter was before v0.0.71, which no longer exists, so it matches nothing: write peer(painter) instead]`,
		`[deny rule "painter" (project, /work/.dax/config.json) names the tool the peer painter was before v0.0.71, which no longer exists, so it matches nothing: write peer(painter) instead]`,
	}
	if strings.Join(stale, "\n") != strings.Join(want, "\n") {
		t.Errorf("logged %q, want %q", stale, want)
	}
}

// A rule naming the task tool, or its model claim, which were removed
// in v0.0.80, is told of at the start, once a rule, with what to write in
// its place; a rule of the project's as one of the user's. The session
// starts with a specifier on task_model, which had a matcher.
func TestAStaleRuleOfTheTaskToolIsLogged(t *testing.T) {
	user := func(r policy.Rules) *policy.Settings {
		return &policy.Settings{Builtin: true, Fallback: "ask", UserPath: "/home/u/.dax/config.json", User: r}
	}
	const said = "names the task tool, removed in v0.0.80, so it matches nothing: "
	for _, tc := range []struct {
		name   string
		policy *policy.Settings
		want   []string
	}{
		{name: "allow", policy: user(policy.Rules{Allow: []string{"task", "task_model", "task_model(opus-*)"}}), want: []string{
			`[allow rule "task" (user, /home/u/.dax/config.json) ` + said + `nothing is needed in its place, since the peer tools are allowed]`,
			`[allow rule "task_model" (user, /home/u/.dax/config.json) ` + said + `write peer_model instead]`,
			`[allow rule "task_model(opus-*)" (user, /home/u/.dax/config.json) ` + said + `write peer_model(opus-*) instead]`,
		}},
		{name: "ask", policy: user(policy.Rules{Ask: []string{"task", "task_model", "task_model(opus-*)"}}), want: []string{
			`[ask rule "task" (user, /home/u/.dax/config.json) ` + said + `write peer_create instead]`,
			`[ask rule "task_model" (user, /home/u/.dax/config.json) ` + said + `write peer_model instead]`,
			`[ask rule "task_model(opus-*)" (user, /home/u/.dax/config.json) ` + said + `write peer_model(opus-*) instead]`,
		}},
		{name: "deny, the project's", policy: &policy.Settings{Builtin: true, Fallback: "ask", ProjectPath: "/work/.dax/config.json",
			Project: policy.Rules{Deny: []string{"task", "task_model", "task_model(opus-*)"}}}, want: []string{
			`[deny rule "task" (project, /work/.dax/config.json) ` + said + `write peer_create instead]`,
			`[deny rule "task_model" (project, /work/.dax/config.json) ` + said + `write peer_model instead]`,
			`[deny rule "task_model(opus-*)" (project, /work/.dax/config.json) ` + said + `write peer_model(opus-*) instead]`,
		}},
		{name: "none", policy: user(policy.Rules{Allow: []string{"tasks", "task_output", "task_cancel", "peer_model(opus-*)"}})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var stale []string
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: &peerScript{}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
				Policy:     tc.policy,
				Extensions: []extension.Extension{tasks.New(), a2a.New(a2a.Options{Subagent: scriptedSub})},
				Log: func(format string, args ...any) {
					mu.Lock()
					defer mu.Unlock()
					if l := fmt.Sprintf(format, args...); strings.Contains(l, "v0.0.80") {
						stale = append(stale, l)
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			mu.Lock()
			defer mu.Unlock()
			if strings.Join(stale, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("logged %q, want %q", stale, tc.want)
			}
		})
	}
}

// A rule naming the fork tool, which was removed, is told of as one
// naming task is, and stops no session. Only a bare name can be such a
// rule: the tool had no matcher, so a rule with a specifier failed the
// session's start then as now.
func TestAStaleRuleOfTheForkToolIsLogged(t *testing.T) {
	const said = "names the fork tool, which has been removed, so it matches nothing: "
	for _, tc := range []struct {
		name   string
		policy *policy.Settings
		want   []string
	}{
		{name: "allow", policy: &policy.Settings{Builtin: true, Fallback: "ask", UserPath: "/home/u/.dax/config.json",
			User: policy.Rules{Allow: []string{"fork"}}}, want: []string{
			`[allow rule "fork" (user, /home/u/.dax/config.json) ` + said + `nothing is needed in its place, since the peer tools are allowed]`,
		}},
		{name: "ask", policy: &policy.Settings{Builtin: true, Fallback: "ask", UserPath: "/home/u/.dax/config.json",
			User: policy.Rules{Ask: []string{"fork"}}}, want: []string{
			`[ask rule "fork" (user, /home/u/.dax/config.json) ` + said + `write peer_create instead]`,
		}},
		{name: "deny, the project's", policy: &policy.Settings{Builtin: true, Fallback: "ask", ProjectPath: "/work/.dax/config.json",
			Project: policy.Rules{Deny: []string{"fork"}}}, want: []string{
			`[deny rule "fork" (project, /work/.dax/config.json) ` + said + `write peer_create instead]`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var stale []string
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: &peerScript{}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
				Policy:     tc.policy,
				Extensions: []extension.Extension{a2a.New(a2a.Options{Subagent: scriptedSub})},
				Log: func(format string, args ...any) {
					mu.Lock()
					defer mu.Unlock()
					if l := fmt.Sprintf(format, args...); strings.Contains(l, "matches nothing") {
						stale = append(stale, l)
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			mu.Lock()
			defer mu.Unlock()
			if strings.Join(stale, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("logged %q, want %q", stale, tc.want)
			}
		})
	}
}
