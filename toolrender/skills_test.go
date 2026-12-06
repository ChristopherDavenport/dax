package toolrender

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

func TestASkillReadShowsItsNameAndTheFileRead(t *testing.T) {
	rs := Skills()
	whole := view.Call{Name: "skill", State: view.CallRunning, Args: `{"name":"greet"}`}
	if got, want := head(rs["skill"], whole), "greet"; got != want {
		t.Errorf("skill head: %q, want %q", got, want)
	}
	file := view.Call{Name: "skill", State: view.CallRunning, Args: `{"name":"greet","path":"notes.md"}`}
	if got, want := head(rs["skill"], file), "greet · notes.md"; got != want {
		t.Errorf("skill file head: %q, want %q", got, want)
	}
}

func TestASkillReadCollapsesToItsFirstLine(t *testing.T) {
	rs := Skills()
	c := view.Call{Name: "skill", State: view.CallEnded, Args: `{"name":"greet"}`,
		Output: "Greet the person warmly.\n\nFiles:\n- notes.md\n- tone.md"}
	if got, want := drawn(rs["skill"].Body(c, false)), []string{"Greet the person warmly.", "… 4 more lines (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("collapsed skill: %q, want %q", got, want)
	}
	if got := strings.Join(drawn(rs["skill"].Body(c, true)), "\n"); !strings.Contains(got, "- tone.md") {
		t.Errorf("expanded skill lacks the file list: %q", got)
	}
	failed := view.Call{Name: "skill", State: view.CallEnded, Args: `{"name":"nope"}`,
		Output: `Error: no skill named "nope"`}
	if got, want := drawn(rs["skill"].Body(failed, false)), []string{`no skill named "nope"`}; !slices.Equal(got, want) {
		t.Errorf("failed skill: %q, want %q", got, want)
	}
}

func TestASkillWriteShowsItsNameAndSize(t *testing.T) {
	rs := Skills()
	args := `{"action":"create","name":"fix-migration","description":"Fix a migration.","instructions":"Run the tests."}`
	c := view.Call{Name: "skill_manage", State: view.CallRunning, Args: args}
	if got, want := head(rs["skill_manage"], c), "create fix-migration (14 bytes)"; got != want {
		t.Errorf("skill_manage head: %q, want %q", got, want)
	}
	del := view.Call{Name: "skill_manage", State: view.CallEnded, Args: `{"action":"delete","name":"fix-migration"}`, Output: "Deleted fix-migration"}
	if got, want := head(rs["skill_manage"], del), "delete fix-migration"; got != want {
		t.Errorf("delete head: %q, want %q", got, want)
	}
}

func TestASkillWriteIsLoudAndExpandsToWhatItWrote(t *testing.T) {
	rs := Skills()
	args := `{"action":"create","name":"fix-migration","description":"Fix a migration.","instructions":"Run the tests."}`
	c := view.Call{Name: "skill_manage", State: view.CallEnded, Args: args, Output: "Created fix-migration"}
	if l, ok := rs["skill_manage"].(toolview.Loud); !ok || !l.Loud() {
		t.Error("skill_manage is not loud")
	}
	// Collapsed, the client keeps the tool's one line: the body declines.
	if got := drawn(rs["skill_manage"].Body(c, false)); got != nil {
		t.Errorf("collapsed skill_manage drawn: %q", got)
	}
	if got, want := drawn(rs["skill_manage"].Body(c, true)), []string{"Fix a migration.", "Run the tests."}; !slices.Equal(got, want) {
		t.Errorf("expanded skill_manage: %q, want %q", got, want)
	}
	failed := view.Call{Name: "skill_manage", State: view.CallEnded, Args: args, Output: "Error: a skill named fix-migration exists"}
	if got, want := drawn(rs["skill_manage"].Body(failed, false)), []string{"a skill named fix-migration exists"}; !slices.Equal(got, want) {
		t.Errorf("failed skill_manage: %q, want %q", got, want)
	}
}

// Every skill tool has a renderer in Skills.
func TestSkillsRegistersBothTools(t *testing.T) {
	rs := Skills()
	for _, name := range []string{"skill", "skill_manage"} {
		if _, ok := rs[name]; !ok {
			t.Errorf("%s has no renderer", name)
		}
	}
}
