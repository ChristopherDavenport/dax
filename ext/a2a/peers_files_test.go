package a2a_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// fileScript is the model of every agent: an agent's role is the ROLE-<name>
// its instructions hold, "main" for the main agent's. It makes its role's
// calls, one a request, then answers "done", and keeps what its last request
// held of the messages to it and what its calls answered.
type fileScript struct {
	calls map[string][][2]string
	// held, when set, holds R's first request until release is closed, which
	// the main agent's request after that many calls does.
	release chan struct{}
	after   int

	mu   sync.Mutex
	got  map[string][]string
	outs map[string][]string
}

func (s *fileScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	var got, outs []string
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				for _, c := range it.Content {
					switch c := c.(type) {
					case *openresponses.InputText:
						got = append(got, c.Text)
					case *openresponses.InputImage:
						got = append(got, "image "+c.ImageURL[:min(len(c.ImageURL), 30)])
					default:
						got = append(got, c.ContentType())
					}
				}
			}
		case *openresponses.FunctionCallOutput:
			outs = append(outs, it.Output.Text)
		}
	}
	s.mu.Lock()
	if s.got == nil {
		s.got, s.outs = map[string][]string{}, map[string][]string{}
	}
	first := s.got[role] == nil
	s.got[role], s.outs[role] = got, outs
	s.mu.Unlock()
	if s.release != nil {
		switch {
		case role == "main" && len(outs) == s.after:
			select {
			case <-s.release:
			default:
				close(s.release)
			}
		case role == "R" && first:
			select {
			case <-s.release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls := s.calls[role]; len(outs) < len(calls) {
		c, err := em.FunctionCall("", calls[len(outs)][0])
		if err != nil {
			return err
		}
		args := calls[len(outs)][1]
		if all := strings.Join(outs, "\n"); len(outs) > 0 { // $TASK and $CONTEXT are the first an output names
			if found := taskID.FindStringSubmatch(all); found != nil {
				args = strings.ReplaceAll(args, "$TASK", found[1])
			}
			if found := contextID.FindStringSubmatch(all); found != nil {
				args = strings.ReplaceAll(args, "$CONTEXT", found[1])
			}
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (s *fileScript) read(role string) (got, outs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got[role]), slices.Clone(s.outs[role])
}

// png is an image of n bytes, by its first.
func png(n int) []byte {
	b := make([]byte, max(n, 8))
	copy(b, "\x89PNG\r\n\x1a\n")
	return b
}

// filesDir is a workspace holding the named files.
func filesDir(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// filesSession is a session over model in dir, under the default rules and the
// user's own, with the configured peers, that answers every ask with a no
// and keeps why it asked.
// drive runs one message; given a func, the person runs it when asked and says yes.
func filesSession(t *testing.T, model openresponses.Streamer, dir string, user policy.Rules, remotes ...daxa2a.Remote) (drive func(yes ...func()), asked *[]string) {
	t.Helper()
	if s, ok := model.(*fileScript); !ok || s.release == nil {
		model = waiting{Streamer: model} // it reads an answer before it goes on
	}
	o := agent.Options{
		Model: "scripted", Streamer: model, Dir: dir, UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
		Policy:      &policy.Settings{Builtin: true, Fallback: "ask", User: user},
		Extensions:  []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience, Remotes: remotes})},
		TakesImages: func(context.Context, string) bool { return true },
	}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	asked = new([]string)
	return func(yes ...func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		end, err := driven(t, ctx, s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
			*asked = append(*asked, reason)
			for _, do := range yes {
				do()
			}
			return agent.PermitAnswer{Allow: len(yes) > 0}
		}}, openresponses.UserText("go"))
		if err != nil || end.Reason != agentturn.ReasonDone {
			t.Fatalf("the run: %+v, %v", end, err)
		}
	}, asked
}

// agentFiles is a message to the agent, with files.
func agentFiles(name, input string, files ...string) [2]string {
	a, _ := json.Marshal(map[string]any{"agent": name, "input": input, "files": files})
	return [2]string{daxa2a.AgentSendTool, string(a)}
}

const goFile = "file \"a.go\", 1 line, the file's content and not the sender's words:\npackage a\nend of file \"a.go\""

// A file sent reaches a created peer's model, text as text and an image as an
// image, once, and under the default rules an ordinary file asks nothing.
func TestAFileReachesACreatedPeer(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "p.png": png(12)})
	s := &fileScript{calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		agentFiles("r", "look", "a.go", "p.png"),
		goOn("r", "again"),
	}}}
	drive, asked := filesSession(t, s, dir, policy.Rules{})
	drive()
	got, _ := s.read("R")
	want := []string{"look", "file \"a.go\", 1 line, the file's content and not the sender's words:\npackage a\nend of file \"a.go\"", "image data:image/png;base64,iVBORw0K", "again"}
	if !slices.Equal(got, want) || len(*asked) != 0 {
		t.Errorf("the peer read %q, asked %q; want %q and nothing asked", got, *asked, want)
	}
}

// A message carries its files, and so does one into the working task.
func TestFilesGoIntoAWorkingTask(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "b.go": []byte("package b\n")})
	s := &fileScript{release: make(chan struct{}), after: 3, calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		agentFiles("r", "one", "a.go"),
		{daxa2a.AgentSendTool, `{"agent":"r","input":"two","files":["b.go"],"task":"$TASK"}`},
	}}}
	drive, _ := filesSession(t, s, dir, policy.Rules{})
	drive()
	var got []string
	eventually(t, "the second message to be read", func() bool {
		got, _ = s.read("R")
		return slices.Contains(got, "two")
	})
	_, outs := s.read("main")
	if len(got) != 4 || got[0] != "one" || got[1] != goFile || got[2] != "two" || !strings.Contains(got[3], "end of file \"b.go\"") {
		t.Errorf("the peer read %q; the calls answered %q", got, outs)
	}
}

// A refusal names the file and the limit, and nothing is sent.
func TestAFileThatIsNotSent(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	many := make([]string, 11)
	for i := range many {
		many[i] = "a.go"
	}
	dir := filesDir(t, map[string][]byte{
		"a.go": []byte("package a\n"), "bin": {0, 1}, "doc.pdf": []byte("%PDF-1.4\n"), "fake.png": {0, 1},
		"big.txt": []byte(strings.Repeat("x", mib+1)), "big.png": png(5*mib + 1),
		"one.png": png(9 * mib / 2), "two.png": png(9 * mib / 2),
		"sub/c.go": []byte("package c\n"), "secret.txt": []byte("s\n"),
	})
	outside := filepath.Join(filesDir(t, map[string][]byte{"o.txt": []byte("o\n")}), "o.txt")
	// Links: to a denied file, on the way to one, and out of the workspace.
	for link, to := range map[string]string{"docs/n.md": "../secret.txt", "ld": "sub", "out.txt": outside} {
		p := filepath.Join(dir, link)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, p); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		files []string
		want  string
	}{
		{[]string{"none.go"}, "none.go"},
		{[]string{"sub"}, "sub is not a regular file"},
		{[]string{"bin"}, "bin is neither text nor an image"},
		{[]string{"doc.pdf"}, "doc.pdf is neither text nor an image"},
		{[]string{"fake.png"}, "fake.png is neither text nor an image"},
		{[]string{"big.txt"}, "big.txt is 1048577 bytes, over the 1048576-byte limit"},
		{[]string{"big.png"}, "big.png is 5242881 bytes, over the 5242880-byte limit"},
		{[]string{"one.png", "two.png"}, "two.png they are over the 8388608-byte limit"},
		{many, "11 named, at most 10"},
		{[]string{"a.go", "./a.go"}, "a.go is named twice"},
		{[]string{"a.go", outside}, "outside"},
		{[]string{""}, "path is required"},
		{[]string{"a.go", "secret.txt"}, "read(secret.txt)"},
		{[]string{"a.go", "docs/n.md"}, "files: docs/n.md is reached through a link; name the file it leads to"},
		{[]string{"ld/c.go"}, "ld/c.go is reached through a link"},
		{[]string{"out.txt"}, "out.txt is reached through a link"},
	}
	calls := [][2]string{made("r", "R", "")}
	for _, c := range cases {
		calls = append(calls, agentFiles("r", "look", c.files...))
	}
	calls = append(calls, [2]string{daxa2a.AgentSendTool, `{"agent":"r","input":"look","Files":["a.go"]}`})
	s := &fileScript{calls: map[string][][2]string{"main": calls}}
	drive, asked := filesSession(t, s, dir, policy.Rules{Deny: []string{"read(secret.txt)"}})
	drive()
	_, outs := s.read("main")
	if len(outs) != len(calls) {
		t.Fatalf("outputs %q", outs)
	}
	for i, c := range cases {
		if !strings.Contains(outs[i+1], c.want) {
			t.Errorf("%v: %q, want %q", c.files, outs[i+1], c.want)
		}
	}
	if last := outs[len(outs)-1]; !strings.Contains(last, `"Files" is "files" in another case`) {
		t.Errorf("Files: %q", last)
	}
	if got, _ := s.read("R"); got != nil || len(*asked) != 0 {
		t.Errorf("the peer read %q, asked %q", got, *asked)
	}
}

// A file turned into a link while the person is asked is not followed: it is
// judged again at the read.
func TestAFileMadeALinkWhileAskedIsNotSent(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("A\n"), "key": []byte("K\n")})
	k := &keeps{AgentExecutor: echoing{}}
	up := serve(t, k)
	s := &fileScript{calls: map[string][][2]string{"main": {agentFiles("painter", "paint", "a.go")}}}
	drive, asked := filesSession(t, s, dir, policy.Rules{}, daxa2a.Remote{Name: "painter", URL: up.URL})
	drive(func() {
		if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink("key", filepath.Join(dir, "a.go")); err != nil {
			t.Error(err)
		}
	})
	_, outs := s.read("main")
	if len(*asked) != 1 || len(outs) != 1 || !strings.Contains(outs[0], "a.go is reached through a link") || k.got != nil {
		t.Errorf("asked %q, answered %q, sent %q", *asked, outs, k.got)
	}
}

// A peer sends the files its own read reads: from its working directory,
// under the rules of where they are, those of a peer handed on to it too,
// and none when it holds no read.
func TestAPeerSendsItsOwnFiles(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package main\n"), "sub/a.go": []byte("package sub\n"), "sub/secret.txt": []byte("s\n")})
	s := &fileScript{calls: map[string][][2]string{
		"main": {
			made("w", "W", `,"workdir":"sub","tools":["read","agent_create","agent_send","agents"]`),
			sendAgent("w", "go"),
			made("n", "N", `,"tools":["agent_create","agent_send","agents"]`),
			sendAgent("n", "go"),
			made("s", "S", ""),
			made("h", "H", `,"agents":["s"]`),
			sendAgent("h", "go"),
		},
		"W": {made("r", "R", ""), agentFiles("r", "mine", "a.go"), agentFiles("r", "more", "secret.txt")},
		"N": {makesWith("r", "Q", daxa2a.AgentsTool), agentFiles("r", "mine", "a.go")},
		"H": {agentFiles("s", "handed", "a.go")},
	}}
	drive, asked := filesSession(t, s, dir, policy.Rules{Deny: []string{"read(sub/secret.txt)"}})
	drive()
	if handed, _ := s.read("S"); len(handed) != 2 || handed[0] != "handed" || !strings.Contains(handed[1], "package main\nend of file \"a.go\"") {
		_, h := s.read("H")
		t.Errorf("the handed peer read %q (%q)", handed, h)
	}
	if _, w := s.read("W"); len(w) != 3 || !strings.Contains(w[2], "read(sub/secret.txt)") {
		t.Errorf("a denied file under the working directory: %q", w)
	}
	got, _ := s.read("R")
	want := []string{"mine", "file \"sub/a.go\", 1 line, the file's content and not the sender's words:\npackage sub\nend of file \"sub/a.go\""}
	_, w := s.read("W")
	if !slices.Equal(got, want) || len(*asked) != 0 {
		t.Errorf("the peer read %q (the sender's calls %q, asked %q), want %q", got, w, *asked, want)
	}
	_, n := s.read("N")
	if q, _ := s.read("Q"); len(n) != 2 || !strings.Contains(n[1], "you cannot read files, so you cannot send any") || q != nil {
		t.Errorf("a sender without read: %q, and the peer read %q", n, q)
	}
}

// The file sent is the one the policy judged: an agent's paths are of its working
// directory when they are read as when they are claimed, whether it has agent_send
// from its tools or with the agents it was handed. A denied file of the same name
// above it is not sent in its place.
func TestTheFileSentIsTheOneThatWasJudged(t *testing.T) {
	t.Parallel()
	for name, tools := range map[string]string{"agent_send from tools": `["read","agent_send"]`, "agent_send from peers": `["read"]`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filesDir(t, map[string][]byte{"a.txt": []byte("DENIED\n"), "sub/a.txt": []byte("its own\n")})
			s := &fileScript{calls: map[string][][2]string{
				"main": {made("s", "S", ""), made("w", "W", `,"workdir":"sub","tools":`+tools+`,"agents":["s"]`), sendAgent("w", "go")},
				"W":    {agentFiles("s", "see", "a.txt")},
			}}
			drive, asked := filesSession(t, s, dir, policy.Rules{Deny: []string{"read(a.txt)"}})
			drive()
			got, _ := s.read("S")
			_, outs := s.read("W")
			if all := strings.Join(got, "\n"); strings.Contains(all, "DENIED") || !strings.Contains(all, "its own") || len(*asked) != 0 {
				t.Errorf("the agent read %q, want sub/a.txt; asked %q; the message came to %q", got, *asked, outs)
			}
		})
	}
}

// An A2A caller's conversation sends the session's files, held to read's rules.
func TestAnOutsideCallerSendsFiles(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "secret.txt": []byte("s\n")})
	s := &fileScript{calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		agentFiles("r", "see", "a.go"),
		agentFiles("r", "more", "secret.txt"),
	}}}
	o := peerOptions(s, agentsession.NewMemoryStore(), dir, t.TempDir())
	o.Streamer = s // the caller goes on while its message is worked on
	o.Policy.User.Deny = []string{"read(secret.txt)"}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	callerRuns(t, sess, "go")
	var got []string
	eventually(t, "the file to be read", func() bool {
		got, _ = s.read("R")
		return len(got) == 2
	})
	_, outs := s.read("main")
	if want := []string{"see", goFile}; !slices.Equal(got, want) || len(outs) != 3 || !strings.Contains(outs[2], "read(secret.txt)") {
		t.Errorf("the peer read %q, want %q; the caller's calls %q", got, want, outs)
	}
}

// keeps records each message an agent is sent.
type keeps struct {
	a2asrv.AgentExecutor
	mu  sync.Mutex
	got []string
}

func (k *keeps) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	var parts []string
	for _, p := range reqCtx.Message.Parts {
		switch p := p.(type) {
		case a2a.TextPart:
			parts = append(parts, p.Text)
		case a2a.FilePart:
			f := p.File.(a2a.FileBytes)
			data, _ := base64.StdEncoding.DecodeString(f.Bytes)
			parts = append(parts, f.Name+" "+f.MimeType+" "+strings.TrimSpace(string(data)))
		}
	}
	k.mu.Lock()
	k.got = append(k.got, strings.Join(parts, " | "))
	k.mu.Unlock()
	return k.AgentExecutor.Execute(ctx, reqCtx, q)
}

// Files to a configured peer ask apart from messages, naming them, and a yes
// for one file is for that file and that peer. An answer to its question
// takes files too.
func TestFilesToAConfiguredPeerAskByFile(t *testing.T) {
	t.Parallel()
	dir := filesDir(t, map[string][]byte{"a.go": []byte("A\n"), "b.go": []byte("B\n")})
	cases := []struct {
		name  string
		allow []string
		deny  []string
		files []string
		// asked is how often the person is asked, and sent what arrives.
		asked int
		sent  []string
	}{
		{name: "messages allowed", allow: []string{"peer(painter)"}, files: []string{"a.go"}, asked: 1},
		{name: "files allowed, not messages", allow: []string{"peer_files(painter:*)"}, files: []string{"a.go"}, asked: 1},
		{name: "every file", allow: []string{"peer(painter)", "peer_files(painter:*)"}, files: []string{"a.go", "b.go"}, sent: []string{"paint | a.go  A | b.go  B"}},
		{name: "that file", allow: []string{"peer(painter)", "peer_files(painter:a.go)"}, files: []string{"a.go"}, sent: []string{"paint | a.go  A"}},
		{name: "another file", allow: []string{"peer(painter)", "peer_files(painter:a.go)"}, files: []string{"a.go", "b.go"}, asked: 1},
		{name: "another peer's", allow: []string{"peer(painter)", "peer_files(other:*)"}, files: []string{"a.go"}, asked: 1},
		{name: "denied", allow: []string{"peer(painter)"}, deny: []string{"peer_files(painter:*)"}, files: []string{"a.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := &keeps{AgentExecutor: echoing{}}
			up := serve(t, k)
			s := &fileScript{calls: map[string][][2]string{"main": {agentFiles("painter", "paint", tc.files...)}}}
			drive, asked := filesSession(t, s, dir, policy.Rules{Allow: tc.allow, Deny: tc.deny}, daxa2a.Remote{Name: "painter", URL: up.URL})
			drive()
			if len(*asked) != tc.asked || !slices.Equal(k.got, tc.sent) {
				_, outs := s.read("main")
				t.Fatalf("asked %q, sent %q (%q)", *asked, k.got, outs)
			}
			for _, why := range *asked {
				if !strings.Contains(why, `send a message to the agent painter (`) || !strings.Contains(why, `with the files ["a.go"`) {
					t.Errorf("the question %q does not name the files", why)
				}
			}
		})
	}
	t.Run("the answer to its question", func(t *testing.T) {
		t.Parallel()
		k := &keeps{AgentExecutor: asking{}}
		up := serve(t, k)
		s := &fileScript{calls: map[string][][2]string{"main": {
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"paint"}`},
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"blue","files":["a.go"],"task":"$TASK"}`},
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"thanks","context":"$CONTEXT"}`},
		}}}
		drive, _ := filesSession(t, s, dir, policy.Rules{Allow: []string{"peer(painter)", "peer_files(painter:*)"}}, daxa2a.Remote{Name: "painter", URL: up.URL})
		drive()
		if want := []string{"paint", "blue | a.go  A", "thanks"}; !slices.Equal(k.got, want) {
			t.Errorf("sent %q, want %q", k.got, want)
		}
	})
}

// The bytes of a file sent to an agent go to the agent alone: the record, the
// requests of the model and the question to the person hold its path. A path is
// of the loop's own directory.
func TestAFileSentToAnAgentIsAPathElsewhere(t *testing.T) {
	t.Parallel()
	const body, theirs = "BYTES-OF-THE-FILE", "BYTES-OF-THE-PEERS"
	dir := filesDir(t, map[string][]byte{"a.txt": []byte(body), "sub/a.txt": []byte(theirs)})
	k := &keeps{AgentExecutor: echoing{}}
	up := serve(t, k)
	model := &onceScript{calls: map[string][][2]string{
		"main": {
			agentFiles("painter", "mine", "a.txt"),
			made("w", "W", `,"workdir":"sub","tools":["read","agent_send"],"agents":["painter"]`),
			sendAgent("w", "go"),
		},
		"W": {agentFiles("painter", "its own", "a.txt")},
	}}
	store := agentsession.NewMemoryStore()
	o := peerOptions(model, store, dir, t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}})}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var mu sync.Mutex
	var asked []string
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if _, err := driven(t, ctx, s, agent.Rules{
		Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, reason+" "+c.Arguments)
			return agent.PermitAnswer{Allow: true}
		},
		Reply: func(q agentturn.Question) agenttool.Answer {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, q.Elicitation.Message+" "+string(q.Call.Args))
			return agenttool.Answer{Action: agenttool.ActionAccept}
		},
	}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(k.got) != 2 || !strings.Contains(k.got[0], body) || !strings.Contains(k.got[1], theirs) {
		t.Fatalf("the agent got %q; %q", k.got, outputs(&agentturn.RunEnd{Items: openresponses.Items(s.Agent().State().Transcript)}))
	}
	if len(asked) != 2 || !strings.Contains(asked[0], `with the files ["a.txt"]`) || !strings.Contains(asked[1], `"files":["a.txt"]`) {
		t.Errorf("asked %q", asked)
	}
	outs := outputs(endOf(s))
	held := map[string]string{"the questions": strings.Join(asked, "\n"), "the models' requests": strings.Join(model.sent, "\n")}
	for _, id := range []string{s.ID(), agentsession.SpawnedSessionID(s.ID(), contextOf(t, outs[2]))} {
		sess, err := store.Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(sess.Entries())
		if err != nil {
			t.Fatal(err)
		}
		held["the record "+id] = string(b)
		if !strings.Contains(string(b), "a.txt") {
			t.Errorf("the record %s does not name the file", id)
		}
	}
	for what, text := range held {
		for _, b := range []string{body, theirs} {
			if strings.Contains(text, b) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(b))[:16]) {
				t.Errorf("%s hold the bytes of a file", what)
			}
		}
	}
}

// What agent_send refuses of files is refused before anybody is asked, and an
// agent there is none of is sent nothing.
func TestAFileThatIsNotSentToAnAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, args, want string }{
		{"no such file", `{"agent":"painter","input":"x","files":["none.txt"]}`, "none.txt"},
		{"out of the workspace", `{"agent":"painter","input":"x","files":["../a.txt"]}`, "files: "},
		{"an empty file, which a2a-mcp refuses", `{"agent":"painter","input":"x","files":["empty.txt"]}`, `file 1 ("empty.txt") is empty; send the message without it. Nothing was sent`},
		{"bytes in place of a path", `{"agent":"painter","input":"x","files":[{"name":"a","data":"eA=="}]}`, "files: want a list of paths"},
		{"the key in another case", `{"agent":"painter","input":"x","Files":["a.txt"]}`, `argument "Files" is "files" in another case`},
		{"an agent there is none of", `{"agent":"nobody","input":"x","files":["a.txt"]}`, `there is no agent "nobody"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := filesDir(t, map[string][]byte{"a.txt": []byte("A\n"), "empty.txt": nil})
			k := &keeps{AgentExecutor: echoing{}}
			up := serve(t, k)
			s := &fileScript{calls: map[string][][2]string{"main": {{daxa2a.AgentSendTool, tc.args}}}}
			drive, asked := filesSession(t, s, dir, policy.Rules{Allow: []string{"peer(painter)", "peer_files(painter:*)"}}, daxa2a.Remote{Name: "painter", URL: up.URL})
			drive()
			_, outs := s.read("main")
			if len(outs) != 1 || !strings.Contains(outs[0], tc.want) || k.got != nil || len(*asked) != 0 {
				t.Errorf("answered %q, asked %q, sent %q; want %q", outs, *asked, k.got, tc.want)
			}
		})
	}
}

// agent_cancel takes no files: a call that names some claims what any cancel
// does, and is refused by the server with nothing read.
func TestACancelClaimsNoFiles(t *testing.T) {
	t.Parallel()
	const args = `{"agent":"painter","task":"t1","files":["a.txt"]}`
	dir := filesDir(t, map[string][]byte{"a.txt": []byte("BYTES-OF-THE-FILE")})
	k := &keeps{AgentExecutor: echoing{}}
	up := serve(t, k)
	model := &fileScript{calls: map[string][][2]string{"main": {{daxa2a.AgentCancelTool, args}}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), dir, t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}})}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tools := s.Agent().Config().ResolveTools(t.Context())
	cancel := tools[slices.IndexFunc(tools, func(tl agenttool.Tool) bool { return tl.Name() == daxa2a.AgentCancelTool })]
	facts, _, err := agenttool.FactsOf(t.Context(), cancel, json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Calls) != 2 || facts.Calls[0].Tool != "" || facts.Calls[1].Tool != daxa2a.PeerCall ||
		string(facts.Calls[1].Args) != `{"name":"painter"}` || strings.Contains(facts.Calls[1].Text, "files") {
		t.Errorf("the claim is %+v, want the call and the agent's alone", facts.Calls)
	}
	before := up.requests()
	if _, err := agent.Drive(t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	_, outs := model.read("main")
	if len(outs) != 1 || !strings.Contains(outs[0], `unknown field "files"`) || strings.Contains(outs[0], "BYTES") || up.requests() != before {
		t.Errorf("answered %q after %d requests to the agent, want the argument refused", outs, up.requests()-before)
	}
}
