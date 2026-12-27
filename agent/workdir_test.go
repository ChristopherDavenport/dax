package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

// A created peer given a workdir works from it: its relative paths and its
// commands start there, its instructions say so, and the file it writes lands
// in the directory. It is focus, not isolation: the same workspace.
func TestAPeerWithAWorkdirWorksFromIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &twoModels{
		parent: scripted{calls: askPeer("write the file", map[string]any{"workdir": "sub"})},
		child: scripted{calls: [][2]string{
			{"bash", `{"command":"pwd"}`},
			{"write", `{"path":"x.txt","content":"hi\n"}`},
			{"read", `{"path":"x.txt"}`},
			{"ls", `{}`},
			{"bash", `{"command":"echo viaroot > ../root.txt"}`},
		}},
	}
	o := withAgents(options(t, model), "")
	write(t, filepath.Join(o.Dir, "sub", "keep"), "")
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	var instructions []string
	o.Streamer = &instructionsSeen{twoModels: model, seen: &instructions}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(o.Dir, "sub", "x.txt")); err != nil || string(b) != "hi\n" {
		t.Errorf("sub/x.txt = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "x.txt")); err == nil {
		t.Error("the file was written at the workspace's root")
	}
	// A command may still name the rest of the workspace: focus, not isolation.
	if b, err := os.ReadFile(filepath.Join(o.Dir, "root.txt")); err != nil || strings.TrimSpace(string(b)) != "viaroot" {
		t.Errorf("root.txt = %q, %v", b, err)
	}
	var saw []string
	for _, v := range model.seen {
		saw = append(saw, v)
	}
	all := strings.Join(saw, "\n")
	for _, want := range []string{filepath.Join(o.Dir, "sub"), "hi", "keep", "x.txt"} {
		if !strings.Contains(all, want) {
			t.Errorf("the peer was not shown %q:\n%s", want, all)
		}
	}
	if !strings.Contains(strings.Join(instructions, "\n"), "Your working directory is sub, inside the shared workspace") {
		t.Errorf("the peer's instructions do not name its working directory")
	}
}

// instructionsSeen records the instructions of every sub-agent request.
type instructionsSeen struct {
	*twoModels
	seen *[]string
}

func (m *instructionsSeen) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		*m.seen = append(*m.seen, req.Instructions)
	}
	return m.twoModels.CreateStream(ctx, req, sink)
}

// A rule on a path applies to what a peer's relative path names: a deny of
// sub/locked/** refuses the write of locked/a.txt by a peer working from sub,
// and the same relative path from the workspace's root is another file.
func TestARulesPathAppliesToAPeersRelativePathInItsWorkdir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	run := func(t *testing.T, args map[string]any) (*twoModels, Options) {
		model := &twoModels{
			parent: scripted{calls: askPeer("write", args)},
			child:  scripted{calls: [][2]string{{"write", `{"path":"locked/a.txt","content":"x"}`}}},
		}
		o := withAgents(options(t, model), "")
		write(t, filepath.Join(o.Dir, "sub", "keep"), "")
		o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: policy.Rules{Deny: []string{"Write(sub/locked/**)"}}}
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
			t.Fatal(err)
		}
		return model, o
	}
	model, o := run(t, map[string]any{"workdir": "sub"})
	if _, err := os.Stat(filepath.Join(o.Dir, "sub", "locked", "a.txt")); err == nil {
		t.Error("the peer wrote a path a deny rule names")
	}
	var saw []string
	for _, v := range model.seen {
		saw = append(saw, v)
	}
	if !strings.Contains(strings.Join(saw, "\n"), "denied by") {
		t.Errorf("the peer was not told the write was denied: %q", saw)
	}
	// With no workdir the same relative path is locked/a.txt at the root, which the rule does not name.
	_, o2 := run(t, nil)
	if _, err := os.Stat(filepath.Join(o2.Dir, "locked", "a.txt")); err != nil {
		t.Errorf("the peer with no workdir could not write locked/a.txt at the root: %v", err)
	}
}

// A workdir that is not a directory of the workspace is refused, naming why,
// and creates no peer.
func TestAPeerIsRefusedAWorkdirOutsideOrMissingOrAFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name, workdir, want string
	}{
		{"outside", "../elsewhere", "outside"},
		{"absolute outside", "/etc", "outside"},
		{"missing", "nope", "no such directory"},
		{"a file", "afile", "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &twoModels{parent: scripted{calls: askPeer("x", map[string]any{"workdir": tc.workdir})}}
			o := withAgents(options(t, model), "")
			write(t, filepath.Join(o.Dir, "afile"), "x")
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
				t.Fatal(err)
			}
			outs := outputs(s)
			if len(outs) == 0 || !strings.Contains(outs[0], "workdir") || !strings.Contains(outs[0], tc.want) {
				t.Errorf("agent_create answered %q, want a refusal naming %q", outs, tc.want)
			}
		})
	}
}

// The workdir is the workspace's: through an executor the peer works from a
// directory of the workspace the executor serves, not of this machine's.
func TestAPeerWithAWorkdirOverAnExecutor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "sub", "keep"), "")
	model := &twoModels{
		parent: scripted{calls: askPeer("write", map[string]any{"workdir": "sub"})},
		child:  scripted{calls: [][2]string{{"write", `{"path":"x.txt","content":"hi\n"}`}, {"bash", `{"command":"pwd"}`}}},
	}
	o := withAgents(offeredOptions(t, model, offerOverDir(t, dir)), "")
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "sub", "x.txt")); err != nil || string(b) != "hi\n" {
		t.Errorf("sub/x.txt in the executor's workspace = %q, %v", b, err)
	}
}

// roleModel tells the main agent, a peer working from sub and its peer, which
// works from sub/deep, by the working directory their instructions name.
type roleModel struct {
	main, child, grand scripted
	mu                 sync.Mutex
	childSaw           []string
}

func (m *roleModel) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	switch {
	case strings.Contains(req.Instructions, "You are the grandchild"):
		return m.grand.CreateStream(ctx, req, sink)
	case strings.Contains(req.Instructions, "Your working directory is sub,"):
		m.mu.Lock()
		m.childSaw = nil
		for _, it := range sentInput(req) {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok {
				m.childSaw = append(m.childSaw, o.Output.Text)
			}
		}
		m.mu.Unlock()
		return m.child.CreateStream(ctx, req, sink)
	}
	return m.main.CreateStream(ctx, req, sink)
}

// A peer that creates a peer with a workdir names it relative to its own, and
// one that names none works from its creator's.
func TestAPeersPeerWorksFromItsCreatorsWorkdirOrOneRelativeToIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name, inner string
		want        string // where the grandchild's file lands, under the project
	}{
		{"relative to its creator's", `,"workdir":"deep"`, "sub/deep/g.txt"},
		{"inherited", ``, "sub/g.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &roleModel{
				main: scripted{calls: askPeer("go", map[string]any{"workdir": "sub", "tools": []string{"agent_create", "agent_send", "agents", "write"}})},
				child: scripted{calls: [][2]string{
					{"agent_create", `{"name":"inner","description":"inner","instructions":"You are the grandchild."` + tc.inner + `,"tools":["write"]}`},
					{"agent_send", `{"agent":"inner","input":"write it"}`},
				}},
				grand: scripted{calls: [][2]string{{"write", `{"path":"g.txt","content":"g"}`}}},
			}
			o := withAgents(options(t, model), "")
			write(t, filepath.Join(o.Dir, "sub", "deep", "keep"), "")
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
				t.Fatal(err)
			}
			t.Logf("outputs %q, the peer saw %q", outputs(s), model.childSaw)
			if b, err := os.ReadFile(filepath.Join(o.Dir, filepath.FromSlash(tc.want))); err != nil || string(b) != "g" {
				t.Errorf("%s = %q, %v", tc.want, b, err)
			}
		})
	}
}

// inputsSeen records the text of every item the sub-agents' requests carried.
type inputsSeen struct {
	*twoModels
	mu   sync.Mutex
	text []string
}

func (m *inputsSeen) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		m.mu.Lock()
		for _, it := range sentInput(req) {
			if msg, ok := it.(*openresponses.Message); ok {
				m.text = append(m.text, msg.Text())
			}
		}
		m.mu.Unlock()
	}
	return m.twoModels.CreateStream(ctx, req, sink)
}

// A peer working from a directory is given the AGENTS.md files from the workspace's
// root down to it as a session started there would be, and a relative path it
// touches brings the nearer ones, resolved against its directory.
func TestAPeersWorkdirGetsItsAgentsMDAndItsRelativePathsBringTheNearerOnes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &twoModels{
		parent: scripted{calls: askPeer("look", map[string]any{"workdir": "sub"})},
		child:  scripted{calls: [][2]string{{"read", `{"path":"deep/x.txt"}`}}},
	}
	seen := &inputsSeen{twoModels: model}
	o := withAgents(options(t, seen), "")
	write(t, filepath.Join(o.Dir, "sub", "AGENTS.md"), "SUB-RULE\n")
	write(t, filepath.Join(o.Dir, "sub", "deep", "AGENTS.md"), "DEEP-RULE\n")
	write(t, filepath.Join(o.Dir, "sub", "deep", "x.txt"), "x\n")
	// A file at the root that is not the peer's to be told of by its directory.
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	seen.mu.Lock()
	all := strings.Join(seen.text, "\n")
	seen.mu.Unlock()
	for _, want := range []string{"SUB-RULE", "DEEP-RULE"} {
		if !strings.Contains(all, want) {
			t.Errorf("the peer was not given %s:\n%s", want, all)
		}
	}
}
