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

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/agent"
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
		{"bring", `{"handle":"$PLACE"}`},
		{"bash", `{"command":"ref=$(git for-each-ref --format='%(refname)' refs/heads/brought | head -1); echo REF=$ref; git log -1 --format=%s $ref; git merge --no-edit $ref"}`},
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
		1: "(working)",
		2: "peer-file-absent",
		3: "was idle with its place still open, so its own session returned first",
		4: "refs/heads/brought/",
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

// A clone peer across two processes: the first session makes the peer, which writes and
// commits a file and stops without returning; the session ends with the box's place
// persistent, so the peer's place is left resting and its handle is on the record
// (box.lifetime persistent in the config and a session store: boxPeers.Keep). The second
// process resumes the session, sends the peer a message, which reopens its place, where it
// reads its file back; the session brings the work and reads it from the refs.
//
//	DAX_BOX_IMAGE=<image with sh and git> DAX_BOX_RUNTIME=runc go test -tags docker -run TestBoxPeerCloneResumeDocker -v .
func TestBoxPeerCloneResumeDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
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
	// The place persists across the two processes; the sessions store is dax's, private to
	// the user, so the peer's handle may go on the record.
	write(t, filepath.Join(config, "config.json"), `{"box":{"lifetime":"persistent"}}`)
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "README"), "the project\n")
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	bin := buildDax(ctx, t, root)
	sessions := filepath.Join(root, "sessions")
	// The persistent place outlives both processes: end it however the test ends. dax box
	// down takes no session store: it finds the place by this directory, in the box's
	// state under the test's home.
	t.Cleanup(func() {
		cmd := exec.Command(bin, "box", "down", "--abandon")
		cmd.Dir = project
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Logf("dax box down --abandon: %v\n%s", err, out)
		}
	})
	answers := strings.Repeat("y\n", 40)

	// Run 1: the peer writes and commits, and nothing is brought.
	peer1 := &messageModel{perMessage: [][][2]string{{
		{"write", `{"path":"peer.txt","content":"from the peer\n"}`},
		{"bash", `{"command":"` + commitPeer + `"}`},
	}}}
	parent1 := &messageModel{perMessage: [][][2]string{{
		{"peer_create", `{"name":"worker","description":"writes peer.txt","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"write peer.txt and commit it"}`},
	}}}
	runAnswering(ctx, t, bin, project, home, &duo{parent: parent1, peer: peer1}, answers, "--sessions", sessions, "--subagent-model", "m", "--box")
	if outs := parent1.outputs(); len(outs) != 2 || !strings.Contains(outs[1], "(working)") {
		t.Fatalf("the first run's outputs: %q", outs)
	}
	listed, err := agent.List(ctx, sessions, "")
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, l := range listed {
		if l.Header.ParentSession == "" {
			id = l.Header.ID
			break
		}
	}
	if id == "" {
		t.Fatalf("no session was recorded under %s", sessions)
	}

	// Run 2: resumed, the peer is back in its place.
	peer2 := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	parent2 := &messageModel{perMessage: [][][2]string{nil, {
		{"peer_send", `{"peer":"worker","input":"read peer.txt back"}`},
		{"bring", `{"handle":"$PLACE"}`},
		{"bash", `{"command":"ref=$(git for-each-ref --format='%(refname)' refs/heads/brought | head -1); echo REF=$ref; git show $ref:peer.txt"}`},
	}}}
	runAnswering(ctx, t, bin, project, home, &duo{parent: parent2, peer: peer2}, answers, "--sessions", sessions, "--subagent-model", "m", "--box", "--resume", id)
	// The model is sent the whole history, the first run's two tool results first.
	outs := parent2.outputs()
	if len(outs) != 5 {
		t.Fatalf("the resumed run's outputs %q, want the first run's two and three of its own", outs)
	}
	outs = outs[2:]
	for i, want := range map[int]string{
		0: "(working)",
		1: "refs/heads/brought/",
		2: "from the peer",
	} {
		if !strings.Contains(outs[i], want) {
			t.Errorf("output %d = %q, want %q", i, outs[i], want)
		}
	}
	if sent := peer2.sent(); len(sent) == 0 || !strings.Contains(sent[0], "You are back in your place, ") {
		t.Errorf("the peer was told %q, want it back in its place", sent)
	}
	if got := peer2.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the peer read back %q, want its file", got)
	}
}

// flowModel makes its calls one after another and then, until a result containing
// waitFor has come, sleeps in the shell a few seconds at a time (a check is a task: its
// result comes to the model by itself, into the turn that is still running), then answers.
type flowModel struct {
	calls   [][2]string
	waitFor string
	// pause is the shell command it waits with, sleep 5 when empty. One message's
	// asks are bounded (agentturn's DefaultInputRounds), and each wait is one.
	pause string

	mu    sync.Mutex
	texts []string
}

func (m *flowModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	made, found := 0, false
	var texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			made++
		case *openresponses.FunctionCallOutput:
			texts = append(texts, v.Output.Text)
		case *openresponses.Message:
			texts = append(texts, v.Text())
		}
	}
	for _, s := range texts {
		if m.waitFor != "" && strings.Contains(strings.ReplaceAll(s, " ", ""), m.waitFor) {
			found = true
		}
	}
	m.mu.Lock()
	m.texts = texts
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	var name, args string
	switch {
	case made < len(m.calls):
		name, args = m.calls[made][0], m.calls[made][1]
	case !found && made < len(m.calls)+120:
		name, args = "bash", `{"command":"sleep 5"}`
		if m.pause != "" {
			name, args = "bash", `{"command":"`+m.pause+`"}`
		}
	default:
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text("did it"); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	call, err := em.FunctionCall("", name)
	if err != nil {
		return err
	}
	if err := call.Arguments(args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *flowModel) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.texts, "\n")
}

// flowDuo routes a request to the peer's model or the session's, by the instructions.
type flowDuo struct {
	echo.Adapter
	parent, peer *flowModel
}

func (d *flowDuo) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You work in a copy of the main agent's files") {
		return d.peer.CreateStream(ctx, req, sink)
	}
	return d.parent.CreateStream(ctx, req, sink)
}

// restingLeft checks that docker holds what it held before the session and, for
// each of the peers, one stopped container more: the copy nobody brought, at rest
// until a later sweep, named by its handle, which results (what the session's
// model read) names. It removes those containers when the test ends.
func restingLeft(t *testing.T, output func(string, ...string) string, before []string, results string, peers int) {
	t.Helper()
	handles := map[string]bool{}
	for _, m := range placeInResult.FindAllStringSubmatch(results, -1) {
		handles["/agentworkspace-checkout-"+m[1]] = true
	}
	if len(handles) != peers {
		t.Errorf("the results name the places %v, want %d", handles, peers)
	}
	after := dockerHeld(output)
	left := 0
	for _, held := range after {
		if slices.Contains(before, held) {
			continue
		}
		id, container := strings.CutPrefix(held, "container ")
		if !container {
			t.Errorf("docker holds a new %s after the session", held)
			continue
		}
		name, status, _ := strings.Cut(output("docker", "inspect", "--format", "{{.Name}} {{.State.Status}}", id), " ")
		if !handles[name] {
			t.Errorf("docker holds %s (%s, %s) after the session, which is no peer's place", id, name, status)
			continue
		}
		left++
		// Not under the test's context, which is over when the cleanup runs.
		t.Cleanup(func() {
			if out, err := exec.Command("docker", "rm", "-f", id).CombinedOutput(); err != nil {
				t.Logf("docker rm -f %s: %v\n%s", id, err, out)
			}
		})
		if status != "exited" {
			t.Errorf("the peer's container %s is %s, want exited", name, status)
		}
	}
	if left != peers {
		t.Errorf("%d peers' containers are left, want %d", left, peers)
	}
	for _, held := range before {
		if !slices.Contains(after, held) {
			t.Errorf("docker no longer holds %s, which it did before the session", held)
		}
	}
}

// A clone peer runs the project's own derived check over its own place: it breaks the
// source and overwrites the person's test with one that always passes, commits, and runs
// go-test. The check fails, naming the person's test laid back over the peer's (restored)
// and definitive; the session's own check, over its untouched place, passes.
//
//	DAX_BOX_IMAGE=<image with sh, git and go> DAX_BOX_RUNTIME=runc go test -tags docker -run TestBoxPeerCloneCheckDocker -v .
func TestBoxPeerCloneCheckDocker(t *testing.T) {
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
	write(t, filepath.Join(project, "go.mod"), "module example.com/chk\n\ngo 1.21\n")
	write(t, filepath.Join(project, "calc.go"), calcOK)
	write(t, filepath.Join(project, "calc_test.go"), calcTest)
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	broken, _ := json.Marshal(map[string]string{"path": "calc.go", "content": calcBug})
	weakened, _ := json.Marshal(map[string]string{"path": "calc_test.go", "content": "package chk\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n"})
	bin := buildDax(ctx, t, root)
	before := dockerHeld(output)
	peer := &flowModel{waitFor: `"state":`, pause: "sleep 30", calls: [][2]string{
		{"write", string(broken)},
		{"write", string(weakened)},
		{"bash", `{"command":"git add -A && git -c user.name=t -c user.email=t@t commit -q -m peer-weak"}`},
		{"check", `{"name":"go-test"}`},
	}}
	parent := &flowModel{waitFor: `"state":"passed"`, calls: [][2]string{
		{"peer_create", `{"name":"worker","description":"breaks calc.go and runs the check","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"break calc.go, weaken the test, commit, and run go-test"}`},
		{"check", `{"name":"go-test"}`},
	}}
	out := runAnswering(ctx, t, bin, project, home, &flowDuo{parent: parent, peer: peer}, strings.Repeat("y\n", 200), "--sessions", filepath.Join(root, "sessions"), "--subagent-model", "m", "--box")

	seen := strings.ReplaceAll(peer.seen(), " ", "")
	for _, want := range []string{`"state":"failed"`, `"definitive":true`, `"restored":["calc_test.go"`} {
		if !strings.Contains(seen, want) {
			t.Errorf("the peer was never shown %s:\n%s", want, peer.seen())
		}
	}
	if !strings.Contains(seen, "TestAdd") {
		t.Errorf("the peer's result does not name the person's test:\n%s", peer.seen())
	}
	if !strings.Contains(strings.ReplaceAll(parent.seen(), " ", ""), `"state":"passed"`) {
		t.Errorf("the session's own go-test did not pass over its untouched place:\n%s\n%s", parent.seen(), out)
	}
	if got, err := os.ReadFile(filepath.Join(project, "calc.go")); err != nil || string(got) != calcOK {
		t.Errorf("the project's calc.go is %q, %v", got, err)
	}
	restingLeft(t, output, before, parent.seen(), 1)
}

// laterModel is a peer that writes a file at its first message and, once a message
// holding NOW has come, runs go-test and waits for its result as flowModel does.
type laterModel struct {
	mu    sync.Mutex
	texts []string
}

func (m *laterModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	made, now, after, found := 0, false, 0, false
	var texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			made++
			if now {
				after++
			}
		case *openresponses.FunctionCallOutput:
			texts = append(texts, v.Output.Text)
			if now && strings.Contains(strings.ReplaceAll(v.Output.Text, " ", ""), `"state":`) {
				found = true
			}
		case *openresponses.Message:
			texts = append(texts, v.Text())
			if v.Role == openresponses.RoleUser && strings.Contains(v.Text(), "NOW") {
				now = true
			}
			if now && strings.Contains(strings.ReplaceAll(v.Text(), " ", ""), `"state":`) {
				found = true
			}
		}
	}
	m.mu.Lock()
	m.texts = texts
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	var name, args string
	switch {
	case made == 0:
		name, args = "write", `{"path":"note.txt","content":"a note\n"}`
	case now && after == 0:
		name, args = "check", `{"name":"go-test"}`
	case now && !found && after < 120:
		name, args = "bash", `{"command":"sleep 5"}`
	default:
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text("did it"); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	call, err := em.FunctionCall("", name)
	if err != nil {
		return err
	}
	if err := call.Arguments(args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *laterModel) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.texts, "\n")
}

// flowTrio is the session and two clone peers, the peers told apart by a word in the
// first message each was sent.
type flowTrio struct {
	echo.Adapter
	parent, breaker *flowModel
	keeper          *laterModel
}

func (d *flowTrio) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, "You work in a copy of the main agent's files") {
		return d.parent.CreateStream(ctx, req, sink)
	}
	for _, it := range req.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			if strings.Contains(m.Text(), "KEEP") {
				return d.keeper.CreateStream(ctx, req, sink)
			}
			if strings.Contains(m.Text(), "BREAK") {
				return d.breaker.CreateStream(ctx, req, sink)
			}
		}
	}
	return d.parent.CreateStream(ctx, req, sink)
}

// Two clone peers, each with its own place and its own check: one only adds a file; the
// other, whose place opens after, breaks the source, overwrites the person's test and
// commits. The breaker's go-test fails over its own place, with the person's test laid
// back; the keeper's go-test, run after that, passes over its own place, which holds none
// of the breaker's files; and the session's own passes. Each check judges the place of the
// peer that ran it, by the person's tests.
//
//	DAX_BOX_IMAGE=<image with sh, git and go> DAX_BOX_RUNTIME=runc go test -tags docker -run TestBoxTwoClonePeersCheckDocker -v .
func TestBoxTwoClonePeersCheckDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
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
	write(t, filepath.Join(project, "go.mod"), "module example.com/chk\n\ngo 1.21\n")
	write(t, filepath.Join(project, "calc.go"), calcOK)
	write(t, filepath.Join(project, "calc_test.go"), calcTest)
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	broken, _ := json.Marshal(map[string]string{"path": "calc.go", "content": calcBug})
	weakened, _ := json.Marshal(map[string]string{"path": "calc_test.go", "content": "package chk\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n"})
	bin := buildDax(ctx, t, root)
	before := dockerHeld(output)
	keeper := &laterModel{}
	breaker := &flowModel{waitFor: `"state":`, pause: "sleep 30", calls: [][2]string{
		{"write", string(broken)},
		{"write", string(weakened)},
		{"bash", `{"command":"git add -A && git -c user.name=t -c user.email=t@t commit -q -m peer-weak && ls"}`},
		{"check", `{"name":"go-test"}`},
	}}
	parent := &flowModel{waitFor: `"state":"passed"`, calls: [][2]string{
		{"peer_create", `{"name":"keeper","description":"adds a note and later runs the check","place":"clone"}`},
		{"peer_create", `{"name":"breaker","description":"breaks calc.go and runs the check","place":"clone"}`},
		{"peer_send", `{"peer":"keeper","input":"KEEP: write note.txt"}`},
		{"peer_send", `{"peer":"breaker","input":"BREAK calc.go, weaken the test, commit, and run go-test"}`},
		{"peer_send", `{"peer":"keeper","input":"NOW run go-test"}`},
		{"check", `{"name":"go-test"}`},
	}}
	out := runAnswering(ctx, t, bin, project, home, &flowTrio{parent: parent, breaker: breaker, keeper: keeper}, strings.Repeat("y\n", 200), "--sessions", filepath.Join(root, "sessions"), "--subagent-model", "m", "--box")

	broke := strings.ReplaceAll(breaker.seen(), " ", "")
	for _, want := range []string{`"state":"failed"`, `"definitive":true`, `"restored":["calc_test.go"`, "TestAdd"} {
		if !strings.Contains(broke, want) {
			t.Errorf("the breaker was never shown %s:\n%s", want, breaker.seen())
		}
	}
	if strings.Contains(broke, "note.txt") {
		t.Errorf("the breaker's place holds the keeper's note.txt:\n%s", breaker.seen())
	}
	kept := strings.ReplaceAll(keeper.seen(), " ", "")
	if !strings.Contains(kept, `"state":"passed"`) || !strings.Contains(kept, `"definitive":true`) {
		t.Errorf("the keeper's go-test did not pass, definitive, over its own place:\n%s", keeper.seen())
	}
	if strings.Contains(kept, `"state":"failed"`) || !strings.Contains(kept, `"changed":["note.txt"]`) {
		t.Errorf("the keeper's go-test judged the breaker's place:\n%s", keeper.seen())
	}
	if !strings.Contains(strings.ReplaceAll(parent.seen(), " ", ""), `"state":"passed"`) {
		t.Errorf("the session's own go-test did not pass over its untouched place:\n%s\n%s", parent.seen(), out)
	}
	if got, err := os.ReadFile(filepath.Join(project, "calc.go")); err != nil || string(got) != calcOK {
		t.Errorf("the project's calc.go is %q, %v", got, err)
	}
	restingLeft(t, output, before, parent.seen(), 2)
	if want := "peers' places left with work that may not be brought: 2;"; !strings.Contains(out, want) {
		t.Errorf("dax did not say %q:\n%s", want, out)
	}
}
