package dax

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

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/language"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/policy"
)

// goplsRunningUnder lists gopls processes whose working directory is in dir.
func goplsRunningUnder(t *testing.T, dir string) []string {
	t.Helper()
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
		if cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd")); err == nil && strings.HasPrefix(cwd, real) {
			out = append(out, e.Name()+" "+strings.ReplaceAll(string(cmd), "\x00", " "))
		}
	}
	return out
}

// A session whose executor is `dax workspace-mcp serve --language-servers=go`
// has the language tools unprefixed, claimed by dax-language and decided by its
// rules: the person is asked once for the start, the answer names the place of
// the definition, and the server ends with the session.
func TestLanguageToolsThroughAnExecutor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	for name, text := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"a.go":   "package m\n\n// Hello says hi.\nfunc Hello() string { return \"hi\" }\n",
		"b.go":   "package m\n\nfunc Use() string { return Hello() }\n",
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	argv := []string{"env", workspaceMCPEnv + "=1", os.Args[0], "workspace-mcp", "serve", "--dir=" + dir, "--processes", "--language-servers=go"}
	ex, err := agent.DialExecutor(ctx, argv, agent.ExecutorOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	query := `{"file":"b.go","line":3,"symbol":"Hello"}`
	o := agent.Options{
		Model: "scripted", Streamer: &steps{parent: [][2]string{{"definition", query}, {"definition", query}}},
		Dir: dir, Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), language.New(language.Options{Servers: []string{"go"}})},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Executor:   ex,
	}
	s, err := agent.New(ctx, o)
	if err != nil {
		ex.Close()
		t.Fatal(err)
	}
	closed := false
	defer ex.Close()
	defer func() {
		if !closed {
			s.Close()
		}
	}()
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	for _, n := range language.Tools {
		if !slices.Contains(names, n) {
			t.Errorf("the session does not offer %s unprefixed: %v", n, names)
		}
	}
	var asked []string
	rules := agent.Rules{Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		asked = append(asked, c.Name+": "+reason)
		return agent.PermitAnswer{Allow: true}
	}}
	end, err := agent.Drive(ctx, s, rules, openresponses.UserText("where is Hello defined"))
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], "language_server:start:go") {
		t.Errorf("asked %q, want the start of the go server, once", asked)
	}
	var outs []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	if len(outs) != 2 {
		t.Fatalf("outputs %q, want two", outs)
	}
	for _, out := range outs {
		if !strings.Contains(out, "a.go:4") {
			t.Errorf("output %q does not name a.go:4", out)
		}
	}
	if len(goplsRunningUnder(t, dir)) == 0 {
		t.Errorf("no gopls runs on the executor while the session is open")
	}
	closed = true
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The executor is the caller's: the session leaves it open, and its end
	// ends the serve process and the servers that run under it.
	if err := ex.Close(); err != nil {
		t.Logf("closing the executor: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && len(goplsRunningUnder(t, dir)) > 0 {
		time.Sleep(100 * time.Millisecond)
	}
	if left := goplsRunningUnder(t, dir); len(left) > 0 {
		t.Errorf("gopls outlived the session: %v", left)
		out, _ := exec.Command("sh", "-c", `ps -eo pid,ppid,stat,args | grep -E "dax.test|gopls" | grep -v grep | cut -c1-200`).CombinedOutput()
		t.Logf("processes:\n%s", out)
	}
}

// dax-language is built only when language servers are turned on, and a served
// command (`dax execute`, `dax workspace-mcp`) never has it: the library's own
// --language-servers serves the set there, and the two must not offer one set.
func TestDaxLanguageIsBuiltOnlyWhenTurnedOnAndNeverServed(t *testing.T) {
	var p program
	for _, tc := range []struct {
		servers []string
		want    bool
	}{{nil, false}, {[]string{}, false}, {[]string{"go"}, true}} {
		exts, err := p.selected(choice{LanguageServers: tc.servers})
		if err != nil {
			t.Fatal(err)
		}
		if got := hasExtension(exts, language.Name); got != tc.want {
			t.Errorf("language_servers %v: built %v, want %v", tc.servers, got, tc.want)
		}
	}
	served, err := p.servedExtensions(0)
	if err != nil {
		t.Fatal(err)
	}
	if hasExtension(served, language.Name) {
		t.Error("a served command builds dax-language")
	}
}

// In a box the box host config's language_servers decide, not the session's:
// one line says which applies when the session gave its own.
func TestABoxsLanguageServersAreTheBoxHostConfigs(t *testing.T) {
	host := func(servers ...string) boxconfig.HostConfig {
		return boxconfig.HostConfig{LanguageServers: servers, Units: map[string]boxconfig.Unit{"workspace": {}}}
	}
	for _, tc := range []struct {
		name    string
		session []string
		hc      boxconfig.HostConfig
		want    []string
		note    string
	}{
		{"neither", nil, host(), nil, ""},
		{"the box's alone", nil, host("go"), []string{"go"}, ""},
		{"both", []string{"rust"}, host("go"), []string{"go"}, "the box host config's language_servers (profile default: go) applies"},
		{"the session's alone", []string{"go"}, host(), nil, "a box offers none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := config.Settings{LanguageServers: tc.session, Box: &config.BoxSettings{}}
			got, _, _, note, err := boxLanguage(s, tc.hc)
			if err != nil || !slices.Equal(got, tc.want) || !strings.Contains(note, tc.note) || (tc.note == "") != (note == "") {
				t.Errorf("boxLanguage = %v, %q, %v; want %v, %q", got, note, err, tc.want, tc.note)
			}
		})
	}
}

// The command the box runs a place's program by, run as the program it names,
// serves the language set when the box host config asks for it, and not
// otherwise: what the box server relays is only what this offers.
func TestTheBoxsOfferingArgvServesTheLanguageSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		servers []string
		want    bool
	}{{"asked for", []string{"go"}, true}, {"not asked for", nil, false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			dir := t.TempDir()
			made := workspace.Made{Descriptor: workspace.Descriptor{Kind: "local", Root: dir}}
			argv := boxplace.OfferArgsFor(made, "", 0, tc.servers, 2*len(tc.servers))
			if argv[0] != boxplace.OfferPath {
				t.Fatalf("argv %q", argv)
			}
			// The same words, run as this program in place of the binary in the place.
			cmd := asDax(ctx, argv[1:]...)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr lockedBuffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cmd.Process.Kill()
				cmd.Wait()
			}()
			r, err := connect.Connect(ctx, &sdk.IOTransport{Reader: stdout, Writer: stdin}, connect.ConnectOptions{Name: "dax", Version: "test"})
			if err != nil {
				t.Fatalf("connect: %v\n%s", err, stderr.String())
			}
			defer r.Close()
			has := false
			for _, s := range r.Sets() {
				has = has || s.ID == "workspace-mcp/language"
			}
			if has != tc.want {
				t.Errorf("the program serves the language set: %v, want %v", has, tc.want)
			}
		})
	}
}
