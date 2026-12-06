package toolrender

import (
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// Memory are the renderers of dax-memory's tools: a write as the entry
// it names, a patch as its change, a search as its query and its count,
// and conversation_search, which finds earlier sessions, the same way.
// memory_read keeps the client's generic row.
func Memory() toolview.Renderers {
	return toolview.Renderers{
		"memory_save":         memSaveRenderer{},
		"memory_patch":        memPatchRenderer{},
		"memory_forget":       memForgetRenderer{},
		"memory_insert":       memInsertRenderer{},
		"memory_search":       memSearchRenderer{},
		"conversation_search": sessionSearchRenderer{},
	}
}

// entry is the memory entry a call names: "scope/name", or the name when
// the scope is left out (the one scope the store has).
func entry(a args) string {
	if s := a.str("scope"); s != "" {
		return s + "/" + a.str("name")
	}
	return a.str("name")
}

// strs is a string-list field of the arguments, or nil.
func strs(a args, key string) []string {
	list, _ := a.fields[key].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// memSaveRenderer shows a write of a whole entry: its name and size as
// the head, and its content when expanded. The client keeps the tool's
// one-line result (what it replaced), since a write is loud.
type memSaveRenderer struct{}

func (memSaveRenderer) Loud() bool { return true }

func (memSaveRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name", "content") || a.str("name") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, "save "), toolview.S(toolview.Emphasis, entry(a))}
	if a.complete {
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" (%d bytes)", len(a.str("content")))))
	}
	return head, true
}

func (memSaveRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || !expanded {
		return nil, false
	}
	return toolview.Text(toolview.Plain, parseArgs(c.Args).str("content")), true
}

// memInsertRenderer shows a passage kept without a name: the scope as the
// head, its content when expanded. The entry's name is in the result.
type memInsertRenderer struct{}

func (memInsertRenderer) Loud() bool { return true }

func (memInsertRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "content") {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, "insert")}
	if s := a.str("scope"); s != "" {
		head = append(head, toolview.S(toolview.Plain, " "), toolview.S(toolview.Emphasis, s))
	}
	if a.complete {
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" (%d bytes)", len(a.str("content")))))
	}
	return head, true
}

func (memInsertRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || !expanded {
		return nil, false
	}
	return toolview.Text(toolview.Plain, parseArgs(c.Args).str("content")), true
}

// memForgetRenderer shows a removal as the entry it removes; its result
// is one line the client keeps, and a failure its message.
type memForgetRenderer struct{}

func (memForgetRenderer) Loud() bool { return true }

func (memForgetRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name") || a.str("name") == "" {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "forget "), toolview.S(toolview.Emphasis, entry(a))}, true
}

func (memForgetRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	return nil, false
}

// memPatchRenderer shows an edit of an entry as the -/+ count of its
// old and new text, and the change as a diff when expanded: the same
// diff an edit of a file shows.
type memPatchRenderer struct{}

func (memPatchRenderer) Loud() bool { return true }

func (memPatchRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name", "old_text", "new_text") || a.str("name") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, "patch "), toolview.S(toolview.Emphasis, entry(a))}
	if a.complete {
		added, removed := counts(diff(lines(a.str("old_text")), lines(a.str("new_text"))))
		head = append(head,
			toolview.S(toolview.Plain, " "),
			toolview.S(toolview.Added, fmt.Sprintf("+%d", added)),
			toolview.S(toolview.Plain, " "),
			toolview.S(toolview.Removed, fmt.Sprintf("−%d", removed)))
	}
	return head, true
}

func (memPatchRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	var out []toolview.Line
	if msg, failed := failure(c); failed {
		out = errorLines(msg, expanded)
		if !expanded {
			return out, true
		}
	}
	a := parseArgs(c.Args)
	if !a.complete {
		return out, out != nil
	}
	// Entries are Markdown, so the diff is highlighted as a .md file.
	return append(out, diffLines(diff(lines(a.str("old_text")), lines(a.str("new_text"))), expanded, "entry.md")...), true
}

// memSearchRenderer shows a search as its query and the scopes it read,
// and its result as the count the tool wrote, the whole result when
// expanded.
type memSearchRenderer struct{}

func (memSearchRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "query") || a.str("query") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, "search "), toolview.S(toolview.Emphasis, fmt.Sprintf("%q", a.str("query")))}
	if scopes := strs(a, "scopes"); len(scopes) > 0 {
		head = append(head, toolview.S(toolview.Dim, " in "+strings.Join(scopes, ", ")))
	}
	return head, true
}

func (memSearchRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	if expanded {
		return toolview.Text(toolview.Plain, c.Output), true
	}
	ls := lines(c.Output)
	if len(ls) == 0 {
		return []toolview.Line{dim("· nothing found")}, true
	}
	// The first line is the count and the query; the entries follow.
	out := []toolview.Line{dim(ls[0])}
	if n := len(ls) - 1; n > 0 {
		out = append(out, more(n))
	}
	return out, true
}
