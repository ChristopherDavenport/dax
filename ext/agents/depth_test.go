package agents_test

// PROTOTYPE (peer-proto, step 5b, part C): the nesting limit counts
// task inside task whatever engine runs a task.

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// A task the main agent starts may start its own to max_subagent_depth
// levels below it, and a task call past that is refused with the
// setting's name.
func TestTasksNestToTheSessionsDepth(t *testing.T) {
	for _, tc := range []struct {
		name  string
		depth int
		want  int
	}{
		{"none nested", 0, 1},
		{"one level", 1, 2},
		{"two levels", 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Every task starts another, handing task on, until one is
			// refused.
			again := [][2]string{{"task", `{"input":"again","tools":["read","task"]}`}}
			model := &taskModels{parent: scripted{calls: again}, child: scripted{calls: again}}
			o := options(t, model, &agents.Options{})
			o.MaxSubagentDepth = &tc.depth
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			if _, err := prompt(context.Background(), s, "go", nil); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			started, refused := 0, ""
			for _, req := range model.childReqs {
				out := itemsOutputs(req.Input)
				if out == "" {
					started++
				}
				if strings.Contains(out, "max_subagent_depth") {
					refused = out
				}
			}
			if started != tc.want {
				t.Errorf("%d tasks ran, want %d", started, tc.want)
			}
			want := "task: sub-agents nest at most " + string(rune('0'+tc.depth)) + " deep below the ones the main agent starts (max_subagent_depth); do this part yourself"
			if !strings.Contains(refused, want) {
				t.Errorf("the task past the limit read %q, want %q", refused, want)
			}
		})
	}
}
