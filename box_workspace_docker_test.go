//go:build docker && linux

package dax

// Made workspaces through the built binary against real docker (workspace_create,
// agent_create's workspace, workspace_close). They need the image DAX_BOX_IMAGE names,
// which must have sh and git (and go for the check), and DAX_BOX_RUNTIME (see
// place_docker_test.go).
//
//	DAX_BOX_IMAGE=<image> DAX_BOX_RUNTIME=runc go test -tags docker -run Workspace -v .

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// gatedCall is one call of a gatedModel: made once something it has read holds wait,
// spaces aside, "" for at once. With no name it waits and nothing more.
type gatedCall struct{ wait, name, args string }

// gatedModel makes its calls in turn, sleeping in pauseTool while one waits, for two
// minutes at most, and then answers; with ends it answers and is woken instead. Once all
// its calls are made it answers last. $BOX in a call's arguments is the name of the
// session's own workspace, as workspaces said it.
type gatedModel struct {
	calls     []gatedCall
	pauseTool string // bash where empty
	ends      bool
	last      string // "did it" where empty

	mu    sync.Mutex
	texts []string
}

const gatedPause = `{"command":"sleep 5"}`

var worksIn = regexp.MustCompile(`- (\S+): the session's own`)

func (m *gatedModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	made, waited := 0, 0
	var texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			if v.Arguments == gatedPause {
				waited++
			} else {
				made++
			}
		case *openresponses.FunctionCallOutput:
			texts = append(texts, v.Output.Text)
		case *openresponses.Message:
			texts = append(texts, v.Text())
		}
	}
	m.mu.Lock()
	m.texts = texts
	m.mu.Unlock()
	read := strings.Join(texts, "\n")
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	var name, args string
	if made < len(m.calls) {
		c := m.calls[made]
		switch {
		case strings.Contains(strings.ReplaceAll(read, " ", ""), strings.ReplaceAll(c.wait, " ", "")):
			name, args = c.name, c.args
			if found := worksIn.FindStringSubmatch(read); found != nil {
				args = strings.ReplaceAll(args, "$BOX", found[1])
			}
		case waited < 24 && !m.ends:
			name, args = "bash", gatedPause
			if m.pauseTool != "" {
				name = m.pauseTool
			}
		}
	}
	if name == "" {
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		text := "did it"
		if made >= len(m.calls) && m.last != "" {
			text = m.last
		}
		if err := msg.Text(text); err != nil {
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

func (m *gatedModel) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.texts, "\n")
}

// madeDuo routes a request to the model of the workspace or the mark its instructions
// name, or to the session's.
type madeDuo struct {
	echo.Adapter
	parent     *gatedModel
	in, marked map[string]*gatedModel
}

func (d *madeDuo) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	for name, m := range d.in {
		if strings.Contains(req.Instructions, "You work in the workspace "+name+",") {
			return m.CreateStream(ctx, req, sink)
		}
	}
	for mark, m := range d.marked {
		if strings.Contains(req.Instructions, mark) {
			return m.CreateStream(ctx, req, sink)
		}
	}
	return d.parent.CreateStream(ctx, req, sink)
}

// madeRig is a project, the built dax and a user's home for it, over the image.
type madeRig struct {
	ctx                context.Context
	bin, project, home string
	sessions           string
	git                []string
	output             func(string, ...string) string
}

func newMadeRig(t *testing.T, files map[string]string) *madeRig {
	t.Helper()
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	t.Cleanup(cancel)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &madeRig{ctx: ctx, project: filepath.Join(root, "project"), home: filepath.Join(root, "home"), sessions: filepath.Join(root, "sessions")}
	r.output = func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	config := filepath.Join(r.home, ".config", "dax")
	for _, d := range []string{r.project, config} {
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
	write(t, filepath.Join(config, "config.json"), `{"workspaces":true}`)
	r.git = []string{"-C", r.project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	for name, content := range files {
		write(t, filepath.Join(r.project, name), content)
	}
	r.output("git", append(r.git, "init", "--quiet")...)
	r.output("git", append(r.git, "add", ".")...)
	r.output("git", append(r.git, "commit", "--quiet", "-m", "init")...)
	r.bin = buildDax(ctx, t, root)
	return r
}

// run runs dax over model, answering yes to what asks.
func (r *madeRig) run(t *testing.T, model *madeDuo, args ...string) string {
	t.Helper()
	return runAnswering(r.ctx, t, r.bin, r.project, r.home, model, strings.Repeat("y\n", 200),
		append([]string{"--sessions", r.sessions, "--subagent-model", "m"}, args...)...)
}

// commits are the subjects of every commit of the project's repository.
func (r *madeRig) commits(t *testing.T) string {
	t.Helper()
	return r.output("git", append(r.git, "log", "--all", "--format=%s")...)
}

// committer is a peer in the workspace name that writes a file and commits it as subject,
// and then answers finished(name).
func committer(name, subject string) *gatedModel {
	return &gatedModel{pauseTool: "mcp__" + name + "__bash", last: finished(name), calls: []gatedCall{
		{"", "mcp__" + name + "__write", `{"path":"` + subject + `.txt","content":"from the peer\n"}`},
		{"", "mcp__" + name + "__bash", `{"command":"git add -A && git -c user.name=t -c user.email=t@t commit -q -m ` + subject + `"}`},
	}}
}

// finished is what the committer in the workspace name answers once its calls are made.
func finished(name string) string { return "FINISHED-" + name }

// given is the calls that hand the made workspace name to a peer of that name and have
// it work, once made. The message's call returns at once, so what follows waits for the
// peer's answer.
func given(name string) []gatedCall {
	return []gatedCall{
		{"Workspace " + name + " is made", "agent_create", `{"name":"in-` + name + `","description":"commits a file","workspace":"` + name + `"}`},
		{"", "agent_send", `{"agent":"in-` + name + `","input":"do your work and commit it"}`},
	}
}

// A workspace made from the directory: a peer given it commits, and closing it lands the
// commit as a branch of the repository; one closed with drop_work lands nothing. One a
// peer made lands, uncommitted work too, when that peer is closed.
func TestWorkspaceFromTheDirectoryDocker(t *testing.T) {
	r := newMadeRig(t, map[string]string{"README": "the project\n", ".gitignore": ".env\n"})
	write(t, filepath.Join(r.project, ".env"), "TOKEN=1\n")
	before := dockerHeld(r.output)
	calls := []gatedCall{{"", "workspace_create", `{"name":"w"}`}}
	calls = append(calls, given("w")...)
	calls = append(calls, gatedCall{finished("w"), "workspace_close", `{"name":"w"}`},
		gatedCall{"Workspace w is closed", "workspace_create", `{"name":"d"}`})
	calls = append(calls, given("d")...)
	calls = append(calls, gatedCall{finished("d"), "workspace_close", `{"name":"d","drop_work":true}`},
		gatedCall{"its work is dropped", "agent_create", `{"name":"maker","description":"works apart","instructions":"MARK-maker.","tools":["workspace_create"]}`},
		gatedCall{"", "agent_send", `{"agent":"maker","input":"make a workspace and write in it"}`},
		gatedCall{"MAKER-FINISHED", "bash", `{"command":"sleep 2"}`},
		gatedCall{"", "agent_close", `{"name":"maker"}`},
		gatedCall{wait: "Closed the agent maker."})
	parent := &gatedModel{calls: calls}
	maker := &gatedModel{ends: true, last: "MAKER-FINISHED", calls: []gatedCall{
		{"", "workspace_create", `{"name":"p"}`},
		{"Workspace p is made", "mcp__p__write", `{"path":"loose.txt","content":"not committed\n"}`},
	}}
	out := r.run(t, &madeDuo{parent: parent, in: map[string]*gatedModel{"w": committer("w", "peer-work"), "d": committer("d", "peer-drop")},
		marked: map[string]*gatedModel{"MARK-maker.": maker}})
	for _, want := range []string{".env is not in the place: it looks like a secret", "Workspace w is closed", "Workspace d is closed", "its work is dropped", "Workspace p is closed"} {
		if !strings.Contains(parent.seen(), want) {
			t.Errorf("the session never read %q:\n%s\n%s", want, parent.seen(), out)
		}
	}
	if log := r.commits(t); !strings.Contains(log, "peer-work") || strings.Contains(log, "peer-drop") {
		t.Errorf("the repository's commits: %q", log)
	}
	if files := r.output("git", append(r.git, "log", "--all", "--format=", "--name-only")...); !strings.Contains(files, "loose.txt") {
		t.Errorf("the closed maker's uncommitted file did not come back: %q", files)
	}
	if _, err := os.Stat(filepath.Join(r.project, "peer-work.txt")); err == nil {
		t.Error("the peer's file is in the person's working tree, not on a branch alone")
	}
	if after := dockerHeld(r.output); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the closes, %q before the session", after, before)
	}
}

// A workspace derived in a --box session: closing it brings the peer's commit into the
// session's place, which merges it, and the box's return carries it.
func TestWorkspaceDerivedInABoxDocker(t *testing.T) {
	r := newMadeRig(t, map[string]string{"README": "the project\n"})
	before := dockerHeld(r.output)
	calls := []gatedCall{{"", "workspaces", `{}`}, {"", "workspace_create", `{"name":"w","from":"$BOX"}`}}
	calls = append(calls, given("w")...)
	calls = append(calls, gatedCall{finished("w"), "workspace_close", `{"name":"w"}`},
		gatedCall{"Workspace w is closed", "bash", `{"command":"ref=$(git for-each-ref --format='%(refname)' refs/heads/brought | head -1); echo REF=$ref; git log -1 --format=%s $ref; git merge --no-edit $ref"}`})
	parent := &gatedModel{calls: calls}
	out := r.run(t, &madeDuo{parent: parent, in: map[string]*gatedModel{"w": committer("w", "peer-work")}}, "--box")
	for _, want := range []string{"brought into the workspace ", "REF=refs/heads/brought/w/", "peer-work"} {
		if !strings.Contains(parent.seen(), want) {
			t.Errorf("the session never read %q:\n%s\n%s", want, parent.seen(), out)
		}
	}
	if log := r.commits(t); !strings.Contains(log, "peer-work") {
		t.Errorf("the merged commit did not come back: %q\n%s", log, out)
	}
	if after := dockerHeld(r.output); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the return, %q before the session", after, before)
	}
}

// A peer runs the project's own derived check in a made workspace: it breaks the source,
// overwrites the person's test with one that always passes, commits, and runs go-test.
// The check fails, naming the person's test laid back over the peer's (restored) and
// definitive; the session's own, over its untouched place, passes.
func TestWorkspaceCheckDocker(t *testing.T) {
	r := newMadeRig(t, map[string]string{"go.mod": "module example.com/chk\n\ngo 1.21\n", "calc.go": calcOK, "calc_test.go": calcTest})
	broken, _ := json.Marshal(map[string]string{"path": "calc.go", "content": calcBug})
	weakened, _ := json.Marshal(map[string]string{"path": "calc_test.go", "content": "package chk\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n"})
	peer := &gatedModel{pauseTool: "mcp__w__bash", calls: []gatedCall{
		{"", "mcp__w__write", string(broken)},
		{"", "mcp__w__write", string(weakened)},
		{"", "mcp__w__bash", `{"command":"git add -A && git -c user.name=t -c user.email=t@t commit -q -m peer-weak"}`},
		{"", "mcp__w__check", `{"name":"go-test"}`},
		{wait: `"state":`},
	}}
	calls := []gatedCall{{"", "workspaces", `{}`}, {"", "workspace_create", `{"name":"w","from":"$BOX"}`}}
	calls = append(calls, given("w")...)
	// The peer answers "did it" once its check has its state.
	calls = append(calls, gatedCall{"did it", "check", `{"name":"go-test"}`},
		gatedCall{`"state":"passed"`, "workspace_close", `{"name":"w","drop_work":true}`},
		gatedCall{wait: "its work is dropped"})
	parent := &gatedModel{calls: calls}
	out := r.run(t, &madeDuo{parent: parent, in: map[string]*gatedModel{"w": peer}}, "--box")
	seen := strings.ReplaceAll(peer.seen(), " ", "")
	for _, want := range []string{`"state":"failed"`, `"definitive":true`, `"restored":["calc_test.go"`, "TestAdd"} {
		if !strings.Contains(seen, want) {
			t.Errorf("the peer was never shown %s:\n%s", want, peer.seen())
		}
	}
	for _, want := range []string{`"state":"passed"`, "itsworkisdropped"} {
		if !strings.Contains(strings.ReplaceAll(parent.seen(), " ", ""), want) {
			t.Errorf("the session was never shown %s:\n%s\n%s", want, parent.seen(), out)
		}
	}
	if got, err := os.ReadFile(filepath.Join(r.project, "calc.go")); err != nil || string(got) != calcOK {
		t.Errorf("the project's calc.go is %q, %v", got, err)
	}
	if log := r.commits(t); strings.Contains(log, "peer-weak") {
		t.Errorf("dropped work came back: %q", log)
	}
}
