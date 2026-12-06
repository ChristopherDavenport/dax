package toolrender

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
)

func TestAToolSearchShowsItsQueryOrTheToolsItLoads(t *testing.T) {
	rs := ToolSearch()
	kw := view.Call{Name: "tool_search", State: view.CallRunning, Args: `{"query":"github issues"}`}
	if got, want := head(rs["tool_search"], kw), `"github issues"`; got != want {
		t.Errorf("keyword head: %q, want %q", got, want)
	}
	sel := view.Call{Name: "tool_search", State: view.CallRunning, Args: `{"query":"select:gh_issue_list,gh_issue_view"}`}
	if got, want := head(rs["tool_search"], sel), "load gh_issue_list,gh_issue_view"; got != want {
		t.Errorf("select head: %q, want %q", got, want)
	}
	empty := view.Call{Name: "tool_search", State: view.CallRunning, Args: `{"query":"  "}`}
	if got := head(rs["tool_search"], empty); got != "(declined)" {
		t.Errorf("empty query head: %q, want declined", got)
	}
}

func TestAToolSearchCollapsesItsLoadedTools(t *testing.T) {
	rs := ToolSearch()
	c := view.Call{Name: "tool_search", State: view.CallEnded, Args: `{"query":"select:a,b"}`,
		Output: "2 tool(s) loaded; each can be called from your next step on:\n- a: Lists things.\n- b (loaded already)"}
	want := []string{"2 tool(s) loaded; each can be called from your next step on:", "- a: Lists things.", "- b (loaded already)"}
	if got := drawn(rs["tool_search"].Body(c, false)); !slices.Equal(got, want) {
		t.Errorf("loaded tools: %q, want %q", got, want)
	}
	failed := view.Call{Name: "tool_search", State: view.CallEnded, Args: `{"query":"select:x"}`, Output: "Error: the search store is closed"}
	if got, want := drawn(rs["tool_search"].Body(failed, false)), []string{"the search store is closed"}; !slices.Equal(got, want) {
		t.Errorf("failed tool_search: %q, want %q", got, want)
	}
}

func TestAConversationSearchShowsItsQueryAndLimits(t *testing.T) {
	rs := Memory()
	args := `{"query":"zebra","roles":["user"],"start_date":"2026-12-01","end_date":"2026-12-05"}`
	c := view.Call{Name: "conversation_search", State: view.CallRunning, Args: args}
	if got, want := head(rs["conversation_search"], c), `"zebra" in user · 2026-12-01 to 2026-12-05`; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	from := view.Call{Name: "conversation_search", State: view.CallRunning, Args: `{"query":"zebra","start_date":"2026-12-01"}`}
	if got, want := head(rs["conversation_search"], from), `"zebra" · from 2026-12-01`; got != want {
		t.Errorf("from head: %q, want %q", got, want)
	}
	until := view.Call{Name: "conversation_search", State: view.CallRunning, Args: `{"query":"zebra","end_date":"2026-12-05"}`}
	if got, want := head(rs["conversation_search"], until), `"zebra" · until 2026-12-05`; got != want {
		t.Errorf("until head: %q, want %q", got, want)
	}
}

func TestAConversationSearchCountsItsMatches(t *testing.T) {
	rs := Memory()
	args := `{"query":"zebra"}`
	found := view.Call{Name: "conversation_search", State: view.CallEnded, Args: args,
		Output: "2 message(s) matched, newest conversations first:\n- session s1 \"zebras\", 2026-12-04T10:00:00Z, user: a zebra\n- session s2, 2026-12-03T09:00:00Z, assistant: the zebra"}
	if got, want := drawn(rs["conversation_search"].Body(found, false)), []string{"2 message(s) matched, newest conversations first:", "… 2 more lines (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("collapsed search: %q, want %q", got, want)
	}
	if got := strings.Join(drawn(rs["conversation_search"].Body(found, true)), "\n"); !strings.Contains(got, "session s2") {
		t.Errorf("expanded search lacks the messages: %q", got)
	}
	none := view.Call{Name: "conversation_search", State: view.CallEnded, Args: args, Output: "No message in another conversation matched."}
	if got, want := drawn(rs["conversation_search"].Body(none, false)), []string{"· nothing found"}; !slices.Equal(got, want) {
		t.Errorf("no match: %q, want %q", got, want)
	}
	failed := view.Call{Name: "conversation_search", State: view.CallEnded, Args: args, Output: "Error: start_date is after end_date"}
	if got, want := drawn(rs["conversation_search"].Body(failed, false)), []string{"start_date is after end_date"}; !slices.Equal(got, want) {
		t.Errorf("failed search: %q, want %q", got, want)
	}
}

// conversation_search is drawn by dax-memory's set, and tool_search by
// dax-toolsearch's.
func TestSearchToolsHaveRenderers(t *testing.T) {
	if _, ok := Memory()["conversation_search"]; !ok {
		t.Error("conversation_search has no renderer in Memory")
	}
	if _, ok := ToolSearch()["tool_search"]; !ok {
		t.Error("tool_search has no renderer in ToolSearch")
	}
}
