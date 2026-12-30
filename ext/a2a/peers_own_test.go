package a2a_test

// The task tools of an agent a loop made, over its own tasks.

import (
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A made agent is offered tasks, task_output and task_cancel beside the tools it was
// granted. Its tasks lists the command it started and not the main agent's task; the
// main agent's tasks lists its message to it and, as the agent's, its command; and
// the agent's task_cancel of its own task ends the held task of the message, whose
// answer reaches the main agent. No call is asked about.
func TestACreatedPeerHasItsOwnTaskTools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		grant []string // nil for the default tools
		want  []string
	}{
		{"the default tools", nil, []string{"read", "write", "edit", "glob", "grep", "ls", "bash", "background"}},
		{"bash and background", []string{"bash", "background"}, []string{"bash", "background"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			create := made("builder", "A", "")
			if tc.grant != nil {
				create = makesWith("builder", "A", tc.grant...)
			}
			pidfile := filepath.Join(t.TempDir(), "pid")
			model := script(map[string][][2]string{
				"main": {create, sendAgent("builder", "go")},
				"A":    {startIn(serving(pidfile)), {"tasks", `{}`}},
			})
			s, _, _ := rolesSession(t, model, func(o *agent.Options) { o.Policy.User.Allow = append(o.Policy.User.Allow, "bash") })
			var asked atomic.Int32
			t.Cleanup(replying(t.Context(), s, func(agentturn.Question) agenttool.Answer {
				asked.Add(1)
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}))
			sent := begun(t, s)[1]
			pid := pidIn(t, pidfile)
			waitUntil(t, "the agent to end its turn", func() bool { return model.told("main", `[Event from the agent "builder"`, "A says:") })
			if err := s.Agent().WaitForIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			// The task tools and agent_send come with being an agent.
			want := append(slices.Clone(tc.want), "tasks", "task_output", "task_cancel", daxa2a.AgentSendTool)
			got := slices.Clone(model.of("A").tools)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("the agent is offered %v, want its grant and the task tools %v", got, want)
			}
			read := model.of("A").everRead
			if len(read) != 2 || commands(read[1]) != 1 || !strings.Contains(read[1], "echo $$ > ") || strings.Contains(read[1], "builder: ") {
				t.Fatalf("the agent read %q, want its tasks to list its own command and nothing of the main agent's", read)
			}
			id := heldTask.FindStringSubmatch(read[0])
			if id == nil {
				t.Fatalf("no task in %q", read[0])
			}
			if list := toolOf(t, s, "tasks", `{}`); !strings.Contains(list, `"builder: go"`) || len(commandsOf(t, s, "builder")) != 1 {
				t.Errorf("the main agent's tasks = %q, want its message and the agent's command as the agent's", list)
			}

			model.then(map[string][][2]string{
				"main": {{daxa2a.AgentSendTool, agentCall("builder", "cancel yours now", `,"task":"$TASK"`)}},
				"A":    {{"task_cancel", `{"id":"` + id[1] + `"}`}},
			})
			if out := begun(t, s); len(out) != 1 || !strings.Contains(out[0], "The answer comes with the task already running.") {
				t.Errorf("the message to the working agent = %q", out)
			}
			rest(t, s)
			if late := lateOf(s, sent); late == sent || !strings.Contains(late, " completed; ") || !strings.Contains(late, "A ") {
				t.Errorf("the first message came to %q, want the agent's answer", late)
			}
			waitUntil(t, "the command to be stopped", func() bool { return !runs(pid) })
			if n := asked.Load(); n != 0 {
				t.Errorf("%d questions were put to the person, want none", n)
			}
		})
	}
}

// Two conversations of one agent see each other's ended work (madeTools), and the
// list says whose it is and that no result of it is coming.
func TestAnAgentsOtherConversationListsItsEndedWork(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("builder", "A", "background"), sendAgent("builder", "go")},
		"A":    {startIn("sleep 2; echo THE-RESULT")},
	})
	s, _, _ := rolesSession(t, model, func(o *agent.Options) { o.Policy.User.Allow = append(o.Policy.User.Allow, "bash") })
	begun(t, s)
	waitUntil(t, "the result in the first conversation", func() bool { return model.told("A", "[The late result", "THE-RESULT") })
	rest(t, s)

	model.then(map[string][][2]string{"main": {sendAgent("builder", "and now")}, "A": {{"tasks", `{}`}}})
	begun(t, s)
	rest(t, s)
	got := model.of("A")
	if want := "nothing is running\nended or out of reach, with no result coming to you, the latest first\n"; !strings.HasPrefix(got.read, want) || !strings.HasSuffix(got.read, "(started by your other conversation)") {
		t.Errorf("the other conversation's tasks = %q, want the first one's listed as such", got.read)
	}
	if slices.ContainsFunc(got.users, func(u string) bool { return strings.Contains(u, "THE-RESULT") }) {
		t.Errorf("the other conversation was sent the result: %q", got.users)
	}
}
