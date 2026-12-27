package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/language"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// needGopls skips a test that runs a real language server.
func needGopls(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not on PATH")
	}
}

// goModule writes a Go module of two files into dir: a.go defines Hello at
// line 4, b.go uses it at line 3.
func goModule(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/m\n\ngo 1.21\n")
	write(t, filepath.Join(dir, "a.go"), "package m\n\n// Hello says hi.\nfunc Hello() string { return \"hi\" }\n")
	write(t, filepath.Join(dir, "b.go"), "package m\n\nfunc Use() string { return Hello() }\n")
}

// goplsUnder lists the processes of gopls that run with a working directory
// in dir (Linux only: it reads /proc).
func goplsUnder(t *testing.T, dir string) []string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir("/proc")
	var out []string
	for _, e := range ents {
		cmd, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil || !strings.Contains(string(cmd), "gopls") {
			continue
		}
		cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		if err == nil && strings.HasPrefix(cwd, real) {
			out = append(out, e.Name()+" "+strings.ReplaceAll(string(cmd), "\x00", " "))
		}
	}
	return out
}

// Language tools turned on are dax-language's: a query on a server that is not
// running asks the person for the start, answers with the right place, and a
// second query asks nothing; the session's end ends the server.
func TestLanguageToolsAskOnceForTheStartAndEndWithTheSession(t *testing.T) {
	t.Parallel()
	needGopls(t)
	ctx := context.Background()
	query := `{"file":"b.go","line":3,"symbol":"Hello"}`
	model := &scripted{calls: [][2]string{{"definition", query}, {"definition", query}}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	o.Extensions = append(slices.Clone(o.Extensions), language.New(language.Options{Servers: []string{"go"}}))
	goModule(t, o.Dir)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			s.Close()
		}
	}()
	names := toolNames(s)
	for _, n := range language.Tools {
		if !slices.Contains(names, n) {
			t.Errorf("the session does not offer %s: %v", n, names)
		}
	}
	var asked []string
	if _, err := promptOn(ctx, s, "where is Hello defined", func(c *openresponses.FunctionCall, reason string) bool {
		asked = append(asked, c.Name+": "+reason)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "definition") || !strings.Contains(asked[0], "language_server:start:go") {
		t.Errorf("asked %q, want the start of the go server asked once", asked)
	}
	outs := outputs(s)
	if len(outs) != 2 {
		t.Fatalf("outputs %q, want two", outs)
	}
	for _, out := range outs {
		if !strings.Contains(out, "a.go:4") {
			t.Errorf("output %q does not name a.go:4", out)
		}
	}
	if running := goplsUnder(t, o.Dir); len(running) == 0 {
		t.Errorf("no gopls runs while the session is open")
	}
	closed = true
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && len(goplsUnder(t, o.Dir)) > 0 {
		time.Sleep(100 * time.Millisecond)
	}
	if left := goplsUnder(t, o.Dir); len(left) > 0 {
		t.Errorf("gopls outlived the session: %v", left)
	}
}

// language_server's status, stop and rescan run unasked, and its start asks, as
// a query that would start a server does.
func TestLanguageServerStopAndRescanAreAllowedAndStartAsks(t *testing.T) {
	t.Parallel()
	needGopls(t)
	ctx := context.Background()
	model := &scripted{calls: [][2]string{
		{"language_server", `{"action":"status"}`},
		{"language_server", `{"action":"rescan"}`},
		{"language_server", `{"action":"start","ecosystem":"go"}`},
		{"language_server", `{"action":"stop","ecosystem":"go"}`},
	}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	o.Extensions = append(slices.Clone(o.Extensions), language.New(language.Options{Servers: []string{"go"}}))
	goModule(t, o.Dir)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var asked []string
	if _, err := promptOn(ctx, s, "manage the servers", func(c *openresponses.FunctionCall, reason string) bool {
		asked = append(asked, c.Arguments)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `"start"`) {
		t.Errorf("asked about %q, want the start alone", asked)
	}
	outs := outputs(s)
	if len(outs) != 4 {
		t.Fatalf("outputs %q, want four", outs)
	}
	if !strings.Contains(outs[0], "go") {
		t.Errorf("status %q does not list the go server", outs[0])
	}
	for _, out := range outs {
		if strings.HasPrefix(out, "Error:") {
			t.Errorf("a call failed: %q", out)
		}
	}
}

// Off by default: with no extension built, a session offers no language tool.
func TestLanguageToolsAreOffByDefault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, n := range toolNames(s) {
		if slices.Contains(language.Tools, n) {
			t.Errorf("the session offers %s with language servers off", n)
		}
	}
}

// An executor that serves no language set is refused for an extension that
// would run it, as for any extension with Tools: the session does not start
// with the language tools missing unsaid.
func TestLanguageToolsOnAnExecutorWithoutTheSetAreRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := offeredOptions(t, &scripted{}, offerOver(t, fetchSet))
	o.Extensions = append(o.Extensions, language.New(language.Options{Servers: []string{"go"}}))
	s, err := New(ctx, o)
	if err == nil {
		s.Close()
		t.Fatal("the session started with an executor that does not serve the language set")
	}
	if !strings.Contains(err.Error(), "does not run dax-language") {
		t.Errorf("error %q does not say the executor does not run dax-language", err)
	}
}

// A box configured for language servers whose place's program cannot serve them
// is a session without them, not one that fails to start: the extension, served
// by whoever runs the tools, builds none and claims the set where it is offered.
func TestLanguageToolsServedByAPlaceThatDoesNotServeThemStartTheSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := offeredOptions(t, &scripted{}, offerOver(t, fetchSet))
	o.Extensions = append(o.Extensions, language.New(language.Options{Servers: []string{"go"}, Served: true}))
	s, err := New(ctx, o)
	if err != nil {
		t.Fatalf("the session did not start: %v", err)
	}
	defer s.Close()
	for _, n := range toolNames(s) {
		if slices.Contains(language.Tools, n) {
			t.Errorf("the session offers %s though the place serves no language set", n)
		}
	}
}

// An extension whose tools are not built (SetTools names them, and Tools
// builds none) may still have rules, matchers and a read-only list that name
// them: the session starts and offers none of them.
func TestAnExtensionMayNameSetToolsItDoesNotBuild(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.Extensions = append(o.Extensions, extension.Extension{
		Name:     "dax-unbuilt",
		Set:      extension.ToolSet{ID: "dax/unbuilt", Version: "1"},
		SetTools: []string{"unbuilt"},
		Tools:    func(extension.ToolEnv) []agenttool.Tool { return nil },
		ReadOnly: []string{"unbuilt"},
		Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"unbuilt": {Match: agentpolicy.GlobMatcher("x")}}),
		Policy:   policy.Rules{Allow: []string{"unbuilt"}, Ask: []string{"unbuilt(y)"}},
	})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if names := toolNames(s); slices.Contains(names, "unbuilt") {
		t.Errorf("the session offers a tool nothing built: %v", names)
	}
}
