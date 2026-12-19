//go:build docker && linux

package dax

// A box's peers' places through the built binary against real docker: a created peer
// with place clone works in a copy of the project that the session cannot read, its
// commit is brought under its handle and merged by the session, and the return carries
// the merged commit. It needs the image DAX_BOX_IMAGE names, which must have sh and git,
// and DAX_BOX_RUNTIME (see place_docker_test.go).

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBoxPeerCloneDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	config := filepath.Join(home, ".config", "dax")
	for _, d := range []string{project, config} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	host, err := json.Marshal(map[string]any{
		"runtime":   runtime,
		"units":     map[string]any{"workspace": map[string]any{"kind": "workspace", "image": image}},
		"profiles":  map[string]any{"default": map[string]any{"workspace": "workspace"}},
		"peers_max": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "README"), "the project\n")
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	bin := buildDax(ctx, t, root)
	before := dockerHeld(output)
	peer := &messageModel{perMessage: [][][2]string{{
		{"write", `{"path":"peer.txt","content":"from the peer\n"}`},
		{"bash", `{"command":"` + commitPeer + `"}`},
	}}}
	parent := &messageModel{perMessage: [][][2]string{{
		{"peer_create", `{"name":"worker","description":"writes peer.txt","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"write peer.txt and commit it"}`},
		{"bash", `{"command":"ls; test ! -e peer.txt && echo peer-file-absent"}`},
		{"bring", `{"handle":"p1"}`},
		{"bash", `{"command":"ref=$(git for-each-ref --format='%(refname)' refs/remotes/derived | head -1); echo REF=$ref; git log -1 --format=%s $ref; git merge --no-edit $ref"}`},
		{"read", `{"path":"peer.txt"}`},
	}}}
	model := &duo{parent: parent, peer: peer}
	// The containers that exist while the session runs, in the order they first do: the
	// session's place is the first, a peer's copy a later one.
	var (
		seenMu sync.Mutex
		seen   []string
	)
	polling, stopPolling := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(polling)
		for {
			if out, err := exec.Command("docker", "ps", "-aq", "--no-trunc").Output(); err == nil {
				for _, id := range strings.Fields(string(out)) {
					id = id[:12]
					seenMu.Lock()
					if !slices.Contains(seen, id) && !slices.ContainsFunc(before, func(b string) bool { return strings.Contains(b, id) }) {
						seen = append(seen, id)
					}
					seenMu.Unlock()
				}
			}
			select {
			case <-stopPolling:
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
	}()
	// Answers for what asks in the default mode: the peer's calls and the session's.
	out := runAnswering(ctx, t, bin, project, home, model, strings.Repeat("y\n", 40), "--sessions", filepath.Join(root, "sessions"), "--subagent-model", "m", "--box")

	close(stopPolling)
	<-polling
	outs := parent.outputs()
	if len(outs) != 6 {
		t.Fatalf("the session's outputs %q, want six", outs)
	}
	for i, want := range map[int]string{
		1: "place p1 (working)",
		2: "peer-file-absent",
		3: "p1 was idle with its place still open, so its own session returned first",
		4: "refs/remotes/derived/p1/",
		5: "from the peer",
	} {
		if !strings.Contains(outs[i], want) {
			t.Errorf("output %d = %q, want %q", i, outs[i], want)
		}
	}
	if !strings.Contains(outs[4], "peer-work") {
		t.Errorf("the brought ref's log: %q", outs[4])
	}
	// No container of a peer's copy is named in what the person or the model read.
	seenMu.Lock()
	places := append([]string(nil), seen...)
	seenMu.Unlock()
	if len(places) < 2 {
		t.Fatalf("saw %d containers while the session ran, want the session's and a peer's: %q", len(places), places)
	}
	read := out + "\n" + strings.Join(outs, "\n") + "\n" + strings.Join(peer.sent(), "\n")
	for _, id := range places[1:] {
		if strings.Contains(read, id) {
			t.Errorf("a peer's place %s is named in what was read: %s", id, read)
		}
	}
	for _, want := range []string{" returned:", "landed on "} {
		if !strings.Contains(out, want) {
			t.Errorf("dax did not say %q:\n%s", want, out)
		}
	}
	// The merged commit is in the project's repository, on the branch the return landed.
	if log := output("git", append(git, "log", "--all", "--format=%s")...); !strings.Contains(log, "peer-work") {
		t.Errorf("the merged commit did not come back: %q", log)
	}
	if after := dockerHeld(output); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the return, %q before the session", after, before)
	}
}
