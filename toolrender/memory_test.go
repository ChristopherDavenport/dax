package toolrender

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
)

func TestAMemoryWriteShowsTheEntryAndItsSize(t *testing.T) {
	rs := Memory()
	save := `{"scope":"user","name":"style","content":"Use tabs.\nNo spaces."}`
	running := view.Call{Name: "memory_save", State: view.CallRunning, Args: save}
	if got, want := head(rs["memory_save"], running), "save user/style (20 bytes)"; got != want {
		t.Errorf("save head: %q, want %q", got, want)
	}
	ended := view.Call{Name: "memory_save", State: view.CallEnded, Args: save,
		Output: "Saved user/style (20 of 2000 bytes) 4f2a — created; no earlier entry"}
	// Collapsed, the client keeps the tool's one line: the body declines.
	if got := drawn(rs["memory_save"].Body(ended, false)); got != nil {
		t.Errorf("collapsed save drawn: %q", got)
	}
	if got, want := drawn(rs["memory_save"].Body(ended, true)), []string{"Use tabs.", "No spaces."}; !slices.Equal(got, want) {
		t.Errorf("expanded save: %q, want %q", got, want)
	}
	failed := view.Call{Name: "memory_save", State: view.CallEnded, Args: save,
		Output: "Error: scope user is read-only"}
	if got, want := drawn(rs["memory_save"].Body(failed, false)), []string{"scope user is read-only"}; !slices.Equal(got, want) {
		t.Errorf("failed save: %q, want %q", got, want)
	}
}

func TestAMemoryInsertNamesItsScopeNotAnEntry(t *testing.T) {
	rs := Memory()
	c := view.Call{Name: "memory_insert", State: view.CallEnded,
		Args:   `{"scope":"user-archive","content":"Tabs since 2019."}`,
		Output: "Inserted user-archive/2026-12-05-1200 (16 of 2000 bytes) 9c1e"}
	if got, want := head(rs["memory_insert"], c), "insert user-archive (16 bytes)"; got != want {
		t.Errorf("insert head: %q, want %q", got, want)
	}
	if got, want := drawn(rs["memory_insert"].Body(c, true)), []string{"Tabs since 2019."}; !slices.Equal(got, want) {
		t.Errorf("expanded insert: %q, want %q", got, want)
	}
}

func TestAMemoryPatchShowsItsChange(t *testing.T) {
	rs := Memory()
	args := `{"scope":"user","name":"style","old_text":"Use spaces.","new_text":"Use tabs."}`
	c := view.Call{Name: "memory_patch", State: view.CallEnded, Args: args, Output: "Patched user/style (40 of 2000 bytes) 77ab"}
	if got, want := head(rs["memory_patch"], c), "patch user/style +1 −1"; got != want {
		t.Errorf("patch head: %q, want %q", got, want)
	}
	// Expanded, the change is a diff: the old line out, the new one in.
	got := strings.Join(drawn(rs["memory_patch"].Body(c, true)), "\n")
	if !strings.Contains(got, "Use spaces.") || !strings.Contains(got, "Use tabs.") {
		t.Errorf("expanded patch lacks the change: %q", got)
	}
	failed := view.Call{Name: "memory_patch", State: view.CallEnded, Args: args, Output: "Error: old_text appears 2 times in user/style; it must appear once"}
	if got, want := drawn(rs["memory_patch"].Body(failed, false)), []string{"old_text appears 2 times in user/style; it must appear once"}; !slices.Equal(got, want) {
		t.Errorf("failed patch: %q, want %q", got, want)
	}
}

func TestAMemoryForgetNamesTheEntry(t *testing.T) {
	rs := Memory()
	args := `{"scope":"user","name":"style"}`
	c := view.Call{Name: "memory_forget", State: view.CallEnded, Args: args, Output: "Forgot user/style"}
	if got, want := head(rs["memory_forget"], c), "forget user/style"; got != want {
		t.Errorf("forget head: %q, want %q", got, want)
	}
	if got := drawn(rs["memory_forget"].Body(c, false)); got != nil {
		t.Errorf("a forget drawn: %q", got)
	}
	failed := view.Call{Name: "memory_forget", State: view.CallEnded, Args: args, Output: "Error: user/style is not in memory"}
	if got, want := drawn(rs["memory_forget"].Body(failed, false)), []string{"user/style is not in memory"}; !slices.Equal(got, want) {
		t.Errorf("failed forget: %q, want %q", got, want)
	}
}

func TestAMemorySearchShowsItsQueryAndCount(t *testing.T) {
	rs := Memory()
	args := `{"query":"tabs","scopes":["user","project"]}`
	running := view.Call{Name: "memory_search", State: view.CallRunning, Args: args}
	if got, want := head(rs["memory_search"], running), `search "tabs" in user, project`; got != want {
		t.Errorf("search head: %q, want %q", got, want)
	}
	found := view.Call{Name: "memory_search", State: view.CallEnded, Args: args,
		Output: "1 match in user, project for \"tabs\".\n\nuser/style (9 bytes): Tabs\nUse tabs.\n"}
	if got, want := drawn(rs["memory_search"].Body(found, false)), []string{`1 match in user, project for "tabs".`, "… 3 more lines (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("collapsed search: %q, want %q", got, want)
	}
	if got := strings.Join(drawn(rs["memory_search"].Body(found, true)), "\n"); !strings.Contains(got, "Use tabs.") || !strings.Contains(got, "1 match") {
		t.Errorf("expanded search lacks the result: %q", got)
	}
	none := view.Call{Name: "memory_search", State: view.CallEnded, Args: `{"query":"nope"}`,
		Output: `No entries in user, project match "nope".`}
	if got, want := drawn(rs["memory_search"].Body(none, false)), []string{`No entries in user, project match "nope".`}; !slices.Equal(got, want) {
		t.Errorf("no match: %q, want %q", got, want)
	}
	failed := view.Call{Name: "memory_search", State: view.CallEnded, Args: args, Output: "Error: scope archive is not available"}
	if got, want := drawn(rs["memory_search"].Body(failed, false)), []string{"scope archive is not available"}; !slices.Equal(got, want) {
		t.Errorf("failed search: %q, want %q", got, want)
	}
}

// Every memory write and search has a renderer in Memory.
func TestMemoryRegistersEachWriteAndSearch(t *testing.T) {
	rs := Memory()
	for _, name := range []string{"memory_save", "memory_patch", "memory_forget", "memory_insert", "memory_search"} {
		if _, ok := rs[name]; !ok {
			t.Errorf("%s has no renderer", name)
		}
	}
}
