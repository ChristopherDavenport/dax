package dax

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// parsed is the command args name, its flags parsed from the rest.
func parsed(t *testing.T, args []string) *cobra.Command {
	t.Helper()
	root := newRootCmd(program{name: "dax", version: "test"})
	cmd, rest, err := root.Find(args)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags(rest); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return cmd
}

// Every rule between flags, each way: the flag alone is refused, and
// beside the one it goes with it is not.
func TestFlagRelations(t *testing.T) {
	for _, tc := range []struct {
		args []string
		rels relations
		want string // in the error; empty: none
	}{
		{[]string{"--timeout", "1m"}, rootRelations, "--timeout goes with -p"},
		{[]string{"--result", "r.json"}, rootRelations, "--result goes with -p"},
		{[]string{"--trajectory", "t.json"}, rootRelations, "--trajectory goes with -p"},
		{[]string{"--snapshot=false"}, rootRelations, "--snapshot goes with -p"},
		{[]string{"--timeout", "1m", "-p", ""}, rootRelations, "--timeout goes with -p"},
		{[]string{"--timeout", "1m", "-p", "hi"}, rootRelations, ""},
		{[]string{"--result", "r.json", "--trajectory", "t.json", "--snapshot=false", "--prompt", "hi"}, rootRelations, ""},
		{[]string{"-p", "hi"}, rootRelations, ""},
		// A prompt is a string: "false" is a prompt like any other.
		{[]string{"-p", "false", "--result", "r.json"}, rootRelations, ""},
		{[]string{"--prompt=false", "--timeout", "1m", "--snapshot=false"}, rootRelations, ""},
		{[]string{"serve", "--a2a-escalate"}, serveRelations, "--a2a-escalate goes with --a2a"},
		{[]string{"serve", "--a2a=false", "--a2a-escalate"}, serveRelations, "--a2a-escalate goes with --a2a"},
		{[]string{"serve", "--a2a", "--a2a-escalate"}, serveRelations, ""},
		{[]string{"serve", "--a2a-url", "https://agent.example"}, serveRelations, "--a2a-url goes with --a2a"},
		{[]string{"serve", "--a2a", "--a2a-url", "https://agent.example"}, serveRelations, ""},
		{[]string{"serve", "--tls-cert", "c.pem"}, serveRelations, "--tls-cert and --tls-key go together"},
		{[]string{"serve", "--tls-key", "k.pem"}, serveRelations, "--tls-cert and --tls-key go together"},
		{[]string{"serve", "--tls-cert", "c.pem", "--tls-key", "k.pem"}, serveRelations, ""},
		{[]string{"serve"}, serveRelations, ""},
		{[]string{"execute", "--insecure-no-auth"}, executeRelations, "--insecure-no-auth goes with --listen"},
		{[]string{"execute", "--insecure-no-auth", "--listen", ""}, executeRelations, "--insecure-no-auth goes with --listen"},
		{[]string{"execute", "--insecure-no-auth", "--listen", "0.0.0.0:7777"}, executeRelations, ""},
		{[]string{"workspace", "--tls-ca", "ca.pem"}, workspaceRelations, "--tls-ca goes with --connect"},
		{[]string{"workspace", "--name", "build"}, workspaceRelations, "--name goes with --connect"},
		{[]string{"workspace", "--connect", "wss://h/t", "--name", "build", "--tls-ca", "ca.pem"}, workspaceRelations, ""},
		{[]string{"workspace", "--connect", "wss://h/t", "--listen", "127.0.0.1:0"}, workspaceRelations, "--listen and --connect are exclusive: one serves at an address"},
		{[]string{"workspace", "--connect", "wss://h/t", "--tls-cert", "c.pem", "--tls-key", "k.pem"}, workspaceRelations, "--tls-cert and --connect are exclusive: --tls-cert and --tls-key are --listen's"},
		{[]string{"workspace", "--connect", "wss://h/t", "--tls-key", "k.pem"}, workspaceRelations, "--tls-key and --connect are exclusive"},
		{[]string{"workspace", "--tls-cert", "c.pem"}, workspaceRelations, "--tls-cert and --tls-key go together"},
		{[]string{"workspace", "--tls-cert", "c.pem", "--tls-key", "k.pem", "--listen", "0.0.0.0:0"}, workspaceRelations, ""},
		{[]string{"box", "serve", "--checkout", "https://h/r", "--project", "/p"}, boxServeRelations, "--checkout and --project are exclusive: both name the project; give one"},
		{[]string{"box", "serve", "--ref", "main"}, boxServeRelations, "--ref goes with --checkout"},
		{[]string{"box", "serve", "--checkout", "https://h/r", "--ref", "main"}, boxServeRelations, ""},
		{[]string{"box", "serve", "--project", "/p"}, boxServeRelations, ""},
		{[]string{"box", "down", "--config", "c.json", "NAME"}, boxDownRelations, "--config goes without NAME: box down NAME acts on this machine's docker"},
		{[]string{"box", "down", "--config", "c.json"}, boxDownRelations, ""},
		{[]string{"box", "down", "--state", "NAME"}, boxDownRelations, ""},
	} {
		cmd := parsed(t, tc.args)
		err := tc.rels.check(cmd.Flags(), cmd.Flags().Args())
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
	// The rules name flags their command has.
	for _, c := range []struct {
		args []string
		rels relations
	}{
		{nil, rootRelations}, {[]string{"serve"}, serveRelations}, {[]string{"execute"}, executeRelations},
		{[]string{"workspace"}, workspaceRelations}, {[]string{"box", "serve"}, boxServeRelations}, {[]string{"box", "down"}, boxDownRelations},
	} {
		fs := parsed(t, c.args).Flags()
		for _, g := range slices.Concat(c.rels.goesWith, c.rels.exclusive) {
			for _, n := range []string{g.a, g.b} {
				if fs.Lookup(n) == nil {
					t.Errorf("%v: the rule %v names no flag %s", c.args, g, n)
				}
			}
		}
		for _, g := range c.rels.withoutArgs {
			if fs.Lookup(g.a) == nil {
				t.Errorf("%v: the rule %v names no flag %s", c.args, g, g.a)
			}
		}
		for _, g := range c.rels.together {
			for _, n := range g {
				if fs.Lookup(n) == nil {
					t.Errorf("%v: the rule %v names no flag %s", c.args, g, n)
				}
			}
		}
	}
}

// config.Flags is what was given: nothing for no flag, and each field
// as its flag fills it.
func TestFlagsLandWhenGiven(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want config.Flags
	}{
		{nil, config.Flags{}},
		{[]string{"--sessions", "", "-p", "hi", "--compact", "9", "--skills=false"}, config.Flags{}},
		{[]string{"--model", "m", "--provider", "openai"}, config.Flags{Model: str("m"), Provider: str("openai")}},
		{[]string{"--think=false", "--box=false", "--max-turns", "0"}, config.Flags{Think: ptrTo(false), Box: ptrTo(false), MaxTurns: ptrTo(0)}},
		{[]string{"--memory", "off"}, config.Flags{MemoryDir: str("")}},
		{[]string{"--executor-pass-env", "A, B"}, config.Flags{ExecutorPassEnv: []string{"A", "B"}}},
		{[]string{"--executor-pass-env", ""}, config.Flags{ExecutorPassEnv: []string{}}},
		{[]string{"--agents-md-global", "a" + string(filepath.ListSeparator) + "b c"}, config.Flags{AgentsMDGlobal: []string{"a", "b c"}}},
		{[]string{"--api-key-command", `helper --profile "my one"`}, config.Flags{APIKeyCommand: []string{"helper", "--profile", "my one"}}},
		{[]string{"--api-key-command", ""}, config.Flags{APIKeyCommand: []string{}}},
		{[]string{"--no-policy", "--mode", "plan"}, config.Flags{NoPolicy: true, Mode: str("plan")}},
	} {
		s := &sessionFlags{}
		root := &cobra.Command{Use: "dax"}
		defineFlags(root.Flags(), s.defs())
		defineFlags(root.Flags(), (&frontFlags{}).defs())
		if err := root.ParseFlags(tc.args); err != nil {
			t.Fatal(err)
		}
		got, err := landFlags(root.Flags(), s.defs())
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: flags %+v, want %+v", tc.args, got, tc.want)
		}
	}
}

// The admin commands check their arguments before they touch the store.
func TestSessionsCommandsArgs(t *testing.T) {
	home(t)
	store := t.TempDir()
	for _, tc := range []struct {
		args []string
		want string // in the error; empty: none
	}{
		{[]string{"sessions", "verify"}, "sessions verify: give the session's ID"},
		{[]string{"sessions", "verify", "a", "b"}, `sessions verify: unexpected argument "b"`},
		{[]string{"sessions", "export"}, "sessions export: give the session's ID"},
		{[]string{"sessions", "export", "--out", "d"}, "sessions export: give the session's ID"},
		{[]string{"sessions", "import"}, "sessions import: give the JSONL file"},
		{[]string{"sessions", "repair"}, "sessions repair: give the session's ID"},
		{[]string{"sessions", "repair", "a", "b"}, `sessions repair: unexpected argument "b"`},
		{[]string{"sessions", "gc"}, "sessions gc: give pack or sweep"},
		{[]string{"sessions", "gc", "nonsense"}, `invalid argument "nonsense"`},
		{[]string{"sessions", "gc", "pack", "sweep"}, `sessions gc: unexpected argument "sweep"`},
		{[]string{"sessions", "list", "extra"}, `unknown command "extra"`},
		{[]string{"sessions", "bogus"}, `unknown command "bogus"`},
		{[]string{"sessions", "list", "--sessions", store}, ""},
		{[]string{"sessions", "gc", "pack", "--sessions", store}, ""},
		{[]string{"sessions", "verify", "--sessions", store, "nosuch"}, "nosuch"},
		{[]string{"sessions", "--help"}, ""},
	} {
		err := run(context.Background(), tc.args, program{name: "dax", version: "test"})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// A flag written as the old command line wrote it fails, saying what to
// write now; one that moved names where it went.
func TestOldFlagSpellingsSayWhatToWrite(t *testing.T) {
	home(t)
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-model", "m", "-p", "hi"}, "-model: flags take two dashes now: --model"},
		{[]string{"-model=m", "-p", "hi"}, "-model: flags take two dashes now: --model"},
		// -p would take "rovider" as its prompt: the old spelling fails
		// all the same.
		{[]string{"-provider", "openai"}, "-provider: flags take two dashes now: --provider"},
		{[]string{"-verbose"}, "-verbose: flags take two dashes now: --verbose"},
		{[]string{"-prompt", "hi"}, "-prompt: flags take two dashes now: --prompt"},
		{[]string{"-help"}, "-help: flags take two dashes now: --help"},
		{[]string{"serve", "-listen", "127.0.0.1:0"}, "-listen: flags take two dashes now: --listen"},
		{[]string{"serve", "-sessions", ""}, "-sessions: flags take two dashes now: --sessions"},
		{[]string{"sessions", "list", "-executor", "x"}, "-executor: flags take two dashes now: --executor"},
		{[]string{"sessions", "gc", "-sessions", "x", "pack"}, "-sessions: flags take two dashes now: --sessions"},
		{[]string{"sessions", "export", "-out", "x", "id"}, "-out: flags take two dashes now: --out"},
		// The commands with flags of their own, and what dax runs for
		// itself, which names the older dax that sent it.
		{[]string{"execute", "-root", "/w"}, "-root: flags take two dashes now: --root; an --executor command line takes --flags now"},
		{[]string{"execute", "-insecure-no-auth"}, "-insecure-no-auth: flags take two dashes now: --insecure-no-auth"},
		{[]string{"attach", "-token-file", "f", "http://127.0.0.1:1"}, "-token-file: flags take two dashes now: --token-file"},
		{[]string{"workspace", "-connect", "wss://h/t"}, "-connect: flags take two dashes now: --connect"},
		{[]string{"workspace", "-name=build"}, "-name: flags take two dashes now: --name"},
		{[]string{"box", "serve", "-project", "/p"}, "-project: flags take two dashes now: --project; the dax that started this box host"},
		{[]string{"box", "proxy", "-check", "127.0.0.1:1"}, "-check: flags take two dashes now: --check; a box runs the dax of the box host that made it"},
		{[]string{"box", "down", "-state"}, "-state: flags take two dashes now: --state"},
		{[]string{"box", "up", "-profile", "open"}, "-profile: flags take two dashes now: --profile"},
		// The admin flags are commands of dax sessions.
		{[]string{"-list"}, "--list is dax sessions list now"},
		{[]string{"--list"}, "--list is dax sessions list now"},
		{[]string{"-verify", "id"}, "--verify is dax sessions verify <id> now"},
		{[]string{"-project", "id"}, "--project is dax sessions export <id> now"},
		{[]string{"-out", "dir"}, "dax sessions export <id> --out <dir>"},
		{[]string{"-import", "f"}, "--import is dax sessions import <file> now"},
		{[]string{"-repair", "id"}, "--repair is dax sessions repair <id> now"},
		{[]string{"-gc", "pack"}, "--gc is dax sessions gc pack|sweep now"},
	} {
		err := run(context.Background(), tc.args, program{name: "dax", version: "test"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
	// A value after "--" is no flag, and an unknown one is cobra's to
	// refuse.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-p", "hi", "--", "-model"}, `unknown command "-model"`},
		{[]string{"--nonsense"}, "unknown flag: --nonsense"},
	} {
		err := run(context.Background(), tc.args, program{name: "dax", version: "test"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// A flag's value is the flag's, whatever it looks like: only a word in
// a flag's place is checked for an old spelling.
func TestOldFlagSpellingsSkipFlagValues(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string // in the error; empty: none
	}{
		{[]string{"-p", "-verbose"}, ""},
		{[]string{"-p", "--list"}, ""},
		{[]string{"--prompt", "-model"}, ""},
		{[]string{"--resume", "-gc"}, ""},
		{[]string{"--model", "--listen"}, ""},
		{[]string{"serve", "--sessions", "-verbose"}, ""},
		{[]string{"sessions", "export", "--out", "-out", "id"}, ""},
		// Refused where a flag stands.
		{[]string{"-model", "x"}, "-model: flags take two dashes now: --model"},
		{[]string{"-p", "hi", "-model", "x"}, "-model: flags take two dashes now: --model"},
		{[]string{"--prompt=hi", "-model", "x"}, "-model: flags take two dashes now: --model"},
		{[]string{"--resume=x", "-gc", "pack"}, "--gc is dax sessions gc pack|sweep now"},
		// A bool flag takes no value: the next word is in a flag's place.
		{[]string{"--think", "-list"}, "--list is dax sessions list now"},
		{[]string{"-v", "--listen", "x"}, "--listen is dax serve's"},
	} {
		root := newRootCmd(program{name: "dax", version: "test"})
		cmd, _, err := root.Find(tc.args)
		if err != nil {
			cmd = root
		}
		err = flagGuidance(root, cmd, tc.args)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// Shell completion is cobra's, of the line as the shell wrote it: a
// serve-only flag's value completes as any other.
func TestCompletionIsNotCheckedForOldSpellings(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string // in the output
	}{
		{[]string{cobra.ShellCompRequestCmd, "serve", "--listen", ""}, ":"},
		{[]string{cobra.ShellCompNoDescRequestCmd, "serve", "--tls-cert", ""}, ":"},
		{[]string{cobra.ShellCompRequestCmd, "sessions", "export", "id", "--out", ""}, ":"},
		{[]string{cobra.ShellCompRequestCmd, "sessions", "gc", ""}, "sweep"},
		{[]string{"completion", "zsh"}, "#compdef dax"},
		{[]string{"help", "serve"}, "--listen"},
	} {
		var out bytes.Buffer
		root := newRootCmd(program{name: "dax", version: "test"})
		root.SetOut(&out)
		if err := execute(context.Background(), root, tc.args); err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: no %q in\n%s", tc.args, tc.want, out.String())
		}
	}
}

// No arguments is a line with none: never the process's own, which
// cobra would read for nil.
func TestNilArgsAreNoArguments(t *testing.T) {
	// The test binary's own -test.* flags are ones pflag skips: give the
	// process an argument dax would refuse.
	saved := os.Args
	os.Args = []string{"program", "--its-own-flag", "its-argument"}
	t.Cleanup(func() { os.Args = saved })
	root := newRootCmd(program{name: "dax", version: "test"})
	var got []string
	ran := false
	root.RunE = func(_ *cobra.Command, args []string) error {
		ran, got = true, args
		return nil
	}
	if err := execute(context.Background(), root, nil); err != nil {
		t.Fatal(err)
	}
	if !ran || len(got) != 0 {
		t.Errorf("ran %v with %q, want a run with no arguments", ran, got)
	}
}

// dax serve's own flags are refused on dax, and dax's front's on dax
// serve, each saying whose it is.
func TestFlagsOfTheOtherCommandAreRefused(t *testing.T) {
	home(t)
	t.Chdir(t.TempDir())
	p := program{name: "dax", version: "test"}
	for _, d := range (&serveFlags{}).defs() {
		for _, a := range []string{"--" + d.name, "-" + d.name} {
			err := run(context.Background(), []string{a, "x", "-p", "hi"}, p)
			if want := "--" + d.name + " is dax serve's"; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("dax %s: err = %v, want %q", a, err, want)
			}
		}
	}
	for _, d := range (&frontFlags{}).defs() {
		args := []string{"serve", "--" + d.name}
		if d.shorthand != "" {
			args = []string{"serve", "-" + d.shorthand}
		}
		err := run(context.Background(), args, p)
		if want := "dax serve has no front of its own"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("dax %v: err = %v, want %q", args, err, want)
		}
	}
}

// dax help <command> shows the command's own flags, two dashes each.
func TestSubcommandHelpShowsItsFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"help", "execute"}, []string{"--root", "--kind", "--ref", "--instance", "--project", "--host", "--listen", "--insecure-no-auth", "--max-read-bytes", "--pass-env"}},
		{[]string{"attach", "--help"}, []string{"--token-file", "--tls-ca", "--pricing-file"}},
		{[]string{"help", "workspace"}, []string{"--dir", "--listen", "--connect", "--name", "--tls-ca", "--tls-cert", "--tls-key", "--scopes", "--servers", "--pass-env"}},
		{[]string{"help", "box"}, []string{"status", "down", "pull", "up", "ls", "serve", "proxy"}},
		{[]string{"help", "box", "serve"}, []string{"--config", "--project", "--checkout", "--ref"}},
		{[]string{"box", "proxy", "-h"}, []string{"--listen", "--rules", "--check"}},
		{[]string{"help", "box", "down"}, []string{"--state", "--config"}},
		{[]string{"help", "box", "up"}, []string{"--config", "--profile", "--internet", "--guard"}},
		{[]string{"help", "box", "pull"}, []string{"--config", "--branch", "--force"}},
	} {
		var out bytes.Buffer
		root := newRootCmd(program{name: "dax", version: "test"})
		root.SetOut(&out)
		if err := execute(context.Background(), root, tc.args); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%v: no %s in\n%s", tc.args, w, out.String())
			}
		}
	}
}
