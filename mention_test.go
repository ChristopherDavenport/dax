package dax

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/policy"
)

// fakeMentions is controls whose servers offer resources.
type fakeMentions struct {
	fakeControls
	listed int
}

func (f *fakeMentions) MCPResources(context.Context) []agent.MCPResource {
	f.listed++
	return []agent.MCPResource{
		{Mention: "@team:file:///notes.txt", Name: "notes", Description: "the team's\nnotes \x1b[31m"},
		{Mention: "@team:file:///\x1b]0;x\x07", Name: "evil"},
		{Mention: "@wiki:page/1", Name: "page"},
	}
}

func (f *fakeMentions) MCPMentions(_ context.Context, text string) (openresponses.Items, error) {
	if strings.Contains(text, "@broken:") {
		return nil, errors.New("@broken:x: \x1b[2Jgone")
	}
	if strings.Contains(text, "@team:") {
		return openresponses.Items{openresponses.UserText("<mcp_resource/>")}, nil
	}
	return nil, nil
}

// A typed line is sent with the resources it mentions after it; a
// mention that cannot be read is an error, cleaned, and nothing is
// sent. Over dax attach the line goes as typed (#176).
func TestATypedLineCarriesItsMentions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &fakeMentions{}
	items, err := typedItems(ctx, f, "see @team:file:///notes.txt", nil)
	if err != nil || len(items) != 2 {
		t.Fatalf("items %v, err %v", items, err)
	}
	if _, err := typedItems(ctx, f, "@broken:x", nil); err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("a failed read: %q", err)
	}
	if items, _ := typedItems(ctx, &fakeControls{}, "see @team:file:///notes.txt", nil); len(items) != 1 {
		t.Errorf("over attach %d items", len(items))
	}
	// The terminal client's submit sends the same.
	sub, err := submitLine(nil, f, func() {})(ctx, console.Line{Text: "see @team:file:///notes.txt"})
	if err != nil || len(sub.Prompt) != 2 {
		t.Errorf("submit %+v, %v", sub, err)
	}
}

// @ completes the servers' resources by prefix, the list asked again
// only after a while; a mention carrying a terminal's controls is left
// out, and help is one cleaned line.
func TestAtCompletesTheServersResources(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := &fakeMentions{}
	complete := mentionCompletion(f)
	if got := complete(ctx, console.Completing{Word: "notes"}); got != nil {
		t.Errorf("a word without @: %v", got)
	}
	got := complete(ctx, console.Completing{Word: "@te"})
	if len(got) != 1 || got[0].Text != "@team:file:///notes.txt" || strings.ContainsAny(got[0].Help, "\n\x1b") {
		t.Fatalf("completions %+v", got)
	}
	if got := complete(ctx, console.Completing{Word: "@"}); len(got) != 2 {
		t.Errorf("@ alone: %+v", got)
	}
	if f.listed != 1 {
		t.Errorf("listed %d times, want once while fresh", f.listed)
	}
}

// A slash that starts the input lists the commands, narrowed by what is
// typed: dax's own, each once with its plainest form's help, then the
// session's prompt templates and its servers' prompts. A command that
// takes arguments or a subcommand completes with a space after it, and
// the word after it lists its subcommands and its argument's values,
// the empty word too. A slash later in the input, or two of them, is
// the model's text.
func TestSlashCompletesTheCommands(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	complete := commandCompletion(&templateControls{})
	texts := func(word string) []string {
		var out []string
		for _, c := range complete(ctx, console.Completing{Before: word, Word: word}) {
			out = append(out, c.Text)
		}
		return out
	}
	all := texts("/")
	for _, want := range []string{"/help", "/model ", "/mcp ", "/clear", "/quit", "/exit", "/review ", "/mcp__team__review_pr "} {
		if !slices.Contains(all, want) {
			t.Errorf("a lone slash lacks %q: %q", want, all)
		}
	}
	if n := len(all); n != len(slices.Compact(slices.Sorted(slices.Values(all)))) {
		t.Errorf("a command listed twice: %q", all)
	}
	if got := texts("/mo"); !slices.Equal(got, []string{"/model ", "/mode "}) {
		t.Errorf("/mo completes %q", got)
	}
	got := complete(ctx, console.Completing{Before: "/mcp", Word: "/mcp"})
	if len(got) != 2 || got[0].Text != "/mcp " || got[0].Help != "the MCP servers, where each runs and what it is for" ||
		got[1].Help != "<number>  review a pull request" {
		t.Errorf("/mcp completes %+v", got)
	}
	if got := complete(ctx, console.Completing{Before: "/think", Word: "/think"}); len(got) != 1 || got[0].Help != "on|off  reasoning from the next request" {
		t.Errorf("/think completes %+v", got)
	}
	for _, tc := range []struct {
		before, word string
		want         []string
	}{
		{"/mcp ", "", []string{"add ", "remove "}},
		{"/mcp r", "r", []string{"remove "}},
		{"/mcp  add", "add", []string{"add "}},
		{"/think ", "", []string{"on", "off"}},
		{"/think of", "of", []string{"off"}},
		{"/mode ", "", policy.Modes},
		{"/mode pl", "pl", []string{"plan"}},
		{"/memory ", "", []string{"undo"}},
		{"/skills a", "a", []string{"approve "}},
		{"/model ", "", nil},
		{"/mcp add ", "", nil},
		{"/mcp add x", "x", nil},
		{"/review ", "", nil},
		{"/nope ", "", nil},
		{"//mcp ", "", nil},
		{"say\n/mcp ", "", nil},
	} {
		var got []string
		for _, c := range complete(ctx, console.Completing{Before: tc.before, Word: tc.word}) {
			got = append(got, c.Text)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q completes %q, want %q", tc.before, got, tc.want)
		}
	}
	if got := complete(ctx, console.Completing{Before: "/mcp a", Word: "a"}); len(got) != 1 || got[0].Help != "<name> <command>  start an MCP server; its tools from the next prompt" {
		t.Errorf("/mcp a completes %+v", got)
	}
	for _, c := range []console.Completing{
		{Before: "see /mo", Word: "/mo"},
		{Before: "first\n/mo", Word: "/mo"},
		{Before: "//etc", Word: "//etc"},
		{Before: "mo", Word: "mo"},
	} {
		if got := complete(ctx, c); got != nil {
			t.Errorf("%q completes %+v", c.Before, got)
		}
	}
	// Over dax attach the controls offer no templates and no prompts; the
	// commands are the same list, /return among them.
	if got := commandCompletion(&fakeControls{})(ctx, console.Completing{Before: "/re", Word: "/re"}); len(got) != 2 || got[0].Text != "/resume " || got[1].Text != "/return" {
		t.Errorf("over attach /re completes %+v", got)
	}
	// Every command the list completes is one dax runs.
	for _, c := range commandList {
		if !strings.HasPrefix(c.name, "/") || strings.HasPrefix(c.name, "//") {
			continue
		}
		if _, err := command(ctx, nil, &fakeControls{}, c.name, false); err != nil && strings.HasPrefix(err.Error(), "unknown command") {
			t.Errorf("%s is listed and unknown", c.name)
		}
	}
}

// valueControls has sessions to resume, a server /mcp add started and a
// user directory with a learned skill.
type valueControls struct {
	fakeControls
	dir    string
	listed int
}

func (v *valueControls) Sessions(context.Context) ([]agentsession.Summary, error) {
	v.listed++
	sum := func(id, name string) agentsession.Summary {
		s := agentsession.Summary{Name: name}
		s.Header.ID = id
		return s
	}
	return []agentsession.Summary{sum("s1", "this one"), sum("0a1b-older", "Fix the parser"), sum("0c2d-oldest", "evil \x1b[31m")}, nil
}

func (v *valueControls) UserDir() string { return v.dir }

// The word after a command lists the values the session has for it:
// the other sessions for /resume, by ID or by part of the name; the
// servers /mcp add started for /mcp remove; the skills the model wrote
// for /skills approve. The sessions are listed once while fresh, and a
// name is one cleaned line. Controls that offer none (dax attach)
// complete none.
func TestACommandsValuesCompleteFromTheSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skills.LearnedDir(dir), "release-notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	v := &valueControls{dir: dir}
	v.mcp = []agent.MCPServerInfo{{Name: "cfg"}, {Name: "docs", Added: "docs"}}
	complete := commandCompletion(v)
	texts := func(before, word string) []string {
		var out []string
		for _, c := range complete(ctx, console.Completing{Before: before, Word: word}) {
			out = append(out, c.Text)
		}
		return out
	}
	for _, tc := range []struct {
		before, word string
		want         []string
	}{
		{"/resume ", "", []string{"0a1b-older", "0c2d-oldest"}},
		{"/resume 0a", "0a", []string{"0a1b-older"}},
		{"/resume pars", "pars", []string{"0a1b-older"}},
		{"/resume zz", "zz", nil},
		{"/mcp remove ", "", []string{"docs"}},
		{"/mcp remove c", "c", nil},
		{"/skills approve ", "", []string{"release-notes"}},
		{"/skills approve rel", "rel", []string{"release-notes"}},
	} {
		if got := texts(tc.before, tc.word); !slices.Equal(got, tc.want) {
			t.Errorf("%q completes %q, want %q", tc.before, got, tc.want)
		}
	}
	if v.listed != 1 {
		t.Errorf("the sessions were listed %d times, want once while fresh", v.listed)
	}
	got := complete(ctx, console.Completing{Before: "/resume 0", Word: "0"})
	if len(got) != 2 || !strings.Contains(got[0].Help, `"Fix the parser"`) || strings.ContainsAny(got[1].Help, "\n\x1b") {
		t.Errorf("/resume 0 completes %+v", got)
	}
	attached := commandCompletion(&fakeControls{})
	for _, before := range []string{"/resume ", "/mcp remove ", "/skills approve "} {
		if got := attached(ctx, console.Completing{Before: before}); got != nil {
			t.Errorf("over attach %q completes %+v", before, got)
		}
	}
}
