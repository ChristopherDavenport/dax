package dax

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// A peer made to work in a workspace sends that workspace's files, read through
// the box server's relay, a link refused there too, and not the directory's of
// the same name, though it was given read too.
func TestAPeerInAMadeWorkspaceSendsItsFiles(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, func(o *agent.Options) {
		o.Policy.User = policy.Rules{Deny: []string{"read(secret.txt)"}}
		o.TakesImages = func(context.Context, string) bool { return true }
	})
	send := func(files ...string) peerStep {
		a, _ := json.Marshal(map[string]any{"agent": "r", "input": "see", "files": files})
		return peerStep{name: "agent_send", args: string(a)}
	}
	p := &peerModel{steps: []peerStep{
		send("a.txt", "p.png"),
		send("big.png"),
		send("/etc/hostname"),
		send("link.txt"),
		send("secret.txt"),
		send("none.txt"),
	}}
	got := &peerModel{}
	r.model.peers = map[string]*peerModel{"MARK-P": p, "MARK-R": got}
	r.create(t, `{"name":"w"}`)
	out := r.run(t, [2]string{"agent_create", `{"name":"r","description":"d","instructions":"MARK-R"}`},
		[2]string{"agent_create", `{"name":"p","description":"d","instructions":"MARK-P","workspace":"w","tools":["read"],"agents":["r"]}`})
	dir := r.place(t, "w").dir
	png := func(n int) []byte { return append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, n)...) }
	for name, data := range map[string][]byte{"a.txt": []byte("from w\n"), "secret.txt": []byte("s\n"), "p.png": png(8), "big.png": png(2 << 20)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.opts.Dir, "a.txt"), []byte("from the directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = append(out, r.run(t, [2]string{"agent_send", `{"agent":"p","input":"go"}`})...)
	if len(p.outs) != 6 {
		t.Fatalf("p's calls answered %q; the person's %q", p.outs, out)
	}
	for _, want := range []string{"from w", "file \"a.txt\", 1 line"} {
		if !strings.Contains(got.read, want) {
			t.Errorf("r read %q, without %q (p's first call: %q)", got.read, want, p.outs[0])
		}
	}
	if strings.Contains(got.read, "from the directory") || strings.Count(got.read, "see") != 1 {
		t.Errorf("r read %q", got.read)
	}
	for i, want := range map[int][]string{
		1: {"big.png", "1048576-byte limit"},
		2: {"/etc/hostname: give it relative to your workspace"},
		3: {"link.txt is reached through a link"},
		4: {"read(secret.txt)"},
		5: {"none.txt"},
	} {
		for _, w := range want {
			if !strings.Contains(p.outs[i], w) {
				t.Errorf("call %d answered %q, without %q", i, p.outs[i], w)
			}
		}
	}
	if !slices.Equal(r.asked, []string{"workspace_create"}) {
		t.Errorf("asked %v", r.asked)
	}

	// Resumed, the workspace is gone: the peer is not run, and nothing of
	// the directory's is sent in its files' place.
	sent := got.read
	r.resume(t)
	after := strings.Join(r.run(t, [2]string{"agent_send", `{"agent":"p","input":"again"}`}), "\n")
	if !strings.Contains(after, "it no longer has its workspace w") || got.read != sent || len(p.outs) != 6 {
		t.Errorf("resumed, the send answered %q; r read %q", after, got.read)
	}
	r.create(t, `{"name":"w"}`)

	// A workspace that is closing, or gone, has no files.
	if _, ok := r.env.Workspaces().Files("w"); !ok {
		t.Error("the open workspace has no files")
	}
	_, reopen := r.env.Workspaces().Closing("w")
	_, closing := r.env.Workspaces().Files("w")
	reopen()
	if _, none := r.env.Workspaces().Files("none"); closing || none {
		t.Errorf("files of a closing workspace: %v, of none: %v", closing, none)
	}
}
