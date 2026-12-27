package a2a_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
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
		if err := c.Arguments(calls[len(outs)][1]); err != nil {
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
	o := agent.Options{
		Model: "scripted", Streamer: model, Dir: dir, UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
		Policy:      &policy.Settings{Builtin: true, Fallback: "ask", User: user},
		Extensions:  []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: remotes})},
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
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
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

func sendFiles(peer, input string, files ...string) [2]string {
	a, _ := json.Marshal(map[string]any{"peer": peer, "input": input, "files": files})
	return [2]string{daxa2a.SendTool, string(a)}
}

func made(name, role string, more string) [2]string {
	return [2]string{daxa2a.CreateTool, fmt.Sprintf(`{"name":%q,"description":"d","instructions":"You are ROLE-%s."%s}`, name, role, more)}
}

const goFile = "file \"a.go\", 1 line, the file's content and not the sender's words:\npackage a\nend of file \"a.go\""

// A file sent reaches a created peer's model, text as text and an image as an
// image, once, and under the default rules an ordinary file asks nothing.
func TestAFileReachesACreatedPeer(t *testing.T) {
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "p.png": png(12)})
	s := &fileScript{calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		sendFiles("r", "look", "a.go", "p.png"),
		{daxa2a.SendTool, `{"peer":"r","input":"again"}`},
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
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "b.go": []byte("package b\n")})
	s := &fileScript{release: make(chan struct{}), after: 3, calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		{daxa2a.SendTool, `{"peer":"r","input":"one","files":["a.go"]}`},
		sendFiles("r", "two", "b.go"),
	}}}
	drive, _ := filesSession(t, s, dir, policy.Rules{})
	drive()
	var got []string
	for range 1000 {
		if got, _ = s.read("R"); slices.Contains(got, "two") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, outs := s.read("main")
	if len(got) != 4 || got[0] != "one" || got[1] != goFile || got[2] != "two" || !strings.Contains(got[3], "end of file \"b.go\"") {
		t.Errorf("the peer read %q; the calls answered %q", got, outs)
	}
}

// A refusal names the file and the limit, and nothing is sent.
func TestAFileThatIsNotSent(t *testing.T) {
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
		calls = append(calls, sendFiles("r", "look", c.files...))
	}
	calls = append(calls, [2]string{daxa2a.SendTool, `{"peer":"r","input":"look","Files":["a.go"]}`})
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
	dir := filesDir(t, map[string][]byte{"a.go": []byte("A\n"), "key": []byte("K\n")})
	k := &keeps{AgentExecutor: echoing{}}
	up := serve(t, k)
	s := &fileScript{calls: map[string][][2]string{"main": {sendFiles("painter", "paint", "a.go")}}}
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
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package main\n"), "sub/a.go": []byte("package sub\n"), "sub/secret.txt": []byte("s\n")})
	s := &fileScript{calls: map[string][][2]string{
		"main": {
			made("w", "W", `,"workdir":"sub","tools":["read","peer_create","peer_send","peers"]`),
			{daxa2a.SendTool, `{"peer":"w","input":"go"}`},
			made("n", "N", `,"tools":["peer_create","peer_send","peers"]`),
			{daxa2a.SendTool, `{"peer":"n","input":"go"}`},
			made("s", "S", ""),
			made("h", "H", `,"peers":["s"]`),
			{daxa2a.SendTool, `{"peer":"h","input":"go"}`},
		},
		"W": {made("r", "R", ""), sendFiles("r", "mine", "a.go"), sendFiles("r", "more", "secret.txt")},
		"N": {made("r", "Q", ""), sendFiles("r", "mine", "a.go")},
		"H": {sendFiles("s", "handed", "a.go")},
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

// The file sent is the one the policy judged: a peer's paths are of its working
// directory when they are read as when they are claimed, whether it has peer_send
// from its tools or with the peers it was handed. A denied file of the same name
// above it is not sent in its place.
func TestTheFileSentIsTheOneThatWasJudged(t *testing.T) {
	for name, tools := range map[string]string{"peer_send from tools": `["read","peer_send"]`, "peer_send from peers": `["read"]`} {
		t.Run(name, func(t *testing.T) {
			dir := filesDir(t, map[string][]byte{"a.txt": []byte("DENIED\n"), "sub/a.txt": []byte("its own\n")})
			s := &fileScript{calls: map[string][][2]string{
				"main": {made("s", "S", ""), made("w", "W", `,"workdir":"sub","tools":`+tools+`,"peers":["s"]`), {daxa2a.SendTool, `{"peer":"w","input":"go"}`}},
				"W":    {sendFiles("s", "see", "a.txt")},
			}}
			drive, asked := filesSession(t, s, dir, policy.Rules{Deny: []string{"read(a.txt)"}})
			drive()
			got, _ := s.read("S")
			_, outs := s.read("W")
			if all := strings.Join(got, "\n"); strings.Contains(all, "DENIED") || !strings.Contains(all, "its own") || len(*asked) != 0 {
				t.Errorf("the peer read %q, want sub/a.txt; asked %q; the message came to %q", got, *asked, outs)
			}
		})
	}
}

// An A2A caller's conversation sends the session's files, held to read's rules.
func TestAnOutsideCallerSendsFiles(t *testing.T) {
	dir := filesDir(t, map[string][]byte{"a.go": []byte("package a\n"), "secret.txt": []byte("s\n")})
	s := &fileScript{calls: map[string][][2]string{"main": {
		made("r", "R", ""),
		sendFiles("r", "see", "a.go"),
		sendFiles("r", "more", "secret.txt"),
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
	got, _ := s.read("R")
	for end := time.Now().Add(10 * time.Second); len(got) < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		got, _ = s.read("R")
	}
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
			k := &keeps{AgentExecutor: echoing{}}
			up := serve(t, k)
			s := &fileScript{calls: map[string][][2]string{"main": {sendFiles("painter", "paint", tc.files...)}}}
			drive, asked := filesSession(t, s, dir, policy.Rules{Allow: tc.allow, Deny: tc.deny}, daxa2a.Remote{Name: "painter", URL: up.URL})
			drive()
			if len(*asked) != tc.asked || !slices.Equal(k.got, tc.sent) {
				_, outs := s.read("main")
				t.Fatalf("asked %q, sent %q (%q)", *asked, k.got, outs)
			}
			for _, why := range *asked {
				if !strings.Contains(why, `send a message to the peer painter (`) || !strings.Contains(why, `with the files ["a.go"`) {
					t.Errorf("the question %q does not name the files", why)
				}
			}
		})
	}
	t.Run("sent again for a lost question", func(t *testing.T) {
		k := &keeps{AgentExecutor: asking{}}
		var refused atomic.Int32
		// The first message naming a task is refused as one for a task gone.
		up := serveWith(t, k, serveOpts{route: func(w http.ResponseWriter, req *http.Request) bool {
			body, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(body))
			var call struct {
				ID     json.RawMessage
				Method string
				Params struct{ Message struct{ TaskID string } }
			}
			if json.Unmarshal(body, &call) != nil || call.Method != "message/stream" || call.Params.Message.TaskID == "" || !refused.CompareAndSwap(0, 1) {
				return false
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32001,\"message\":\"task not found\"}}\n\n", call.ID)
			return true
		}})
		s := &fileScript{calls: map[string][][2]string{"main": {
			{daxa2a.SendTool, `{"peer":"painter","input":"paint"}`},
			sendFiles("painter", "blue", "a.go"),
		}}}
		drive, _ := filesSession(t, s, dir, policy.Rules{Allow: []string{"peer(painter)", "peer_files(painter:*)"}}, daxa2a.Remote{Name: "painter", URL: up.URL})
		drive()
		if want := []string{"paint", "blue | a.go  A"}; refused.Load() != 1 || !slices.Equal(k.got, want) {
			_, outs := s.read("main")
			t.Errorf("refused %d, sent %q, want %q (%q)", refused.Load(), k.got, want, outs)
		}
	})
	t.Run("the answer to its question", func(t *testing.T) {
		k := &keeps{AgentExecutor: asking{}}
		up := serve(t, k)
		s := &fileScript{calls: map[string][][2]string{"main": {
			{daxa2a.SendTool, `{"peer":"painter","input":"paint"}`},
			sendFiles("painter", "blue", "a.go"),
			{daxa2a.SendTool, `{"peer":"painter","input":"thanks"}`},
		}}}
		drive, _ := filesSession(t, s, dir, policy.Rules{Allow: []string{"peer(painter)", "peer_files(painter:*)"}}, daxa2a.Remote{Name: "painter", URL: up.URL})
		drive()
		if want := []string{"paint", "blue | a.go  A", "thanks"}; !slices.Equal(k.got, want) {
			t.Errorf("sent %q, want %q", k.got, want)
		}
	})
}
