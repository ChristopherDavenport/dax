package box

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// handshakeChild stands in for the executor: it answers each request on
// its input at once, the handshake's with the capability key set, and ends
// when its input does.
type handshakeChild struct {
	inW  *io.PipeWriter
	outR *io.PipeReader
	done chan struct{}
}

func newHandshakeChild() *handshakeChild {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &handshakeChild{inW: inW, outR: outR, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		defer outW.Close()
		br := bufio.NewReader(inR)
		for {
			line, err := br.ReadBytes('\n')
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(line, &m) == nil && len(m.ID) > 0 && m.Method != "" {
				res := `{}`
				if m.Method == "initialize" {
					res = `{"capabilities":{"experimental":{"` + testKey + `":{}}}}`
				}
				outW.Write([]byte(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + res + "}\n"))
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

func (c *handshakeChild) Stdin() io.WriteCloser { return c.inW }
func (c *handshakeChild) Stdout() io.Reader     { return c.outR }
func (c *handshakeChild) Wait() error           { <-c.done; return nil }

// daemonTest is a box daemon run in this process over the fake docker,
// with a state root of its own. Its box is made by the first session's
// start; each session's executor is a handshakeChild.
type daemonTest struct {
	t    *testing.T
	c    *Client
	f    *fake
	spec Spec
	root string
	done chan error

	mu     sync.Mutex
	starts int
}

func newDaemonTest(t *testing.T, grace time.Duration) *daemonTest {
	t.Helper()
	spec := processSpec(t, Rules{Internet: InternetOff})
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	running := answer{out: "running\t" + specLabel(spec) + "\t" + bin + "\t\t" + spec.Project + "\n"}
	dt := &daemonTest{t: t, spec: spec, root: t.TempDir(), done: make(chan error, 1)}
	dt.f = &fake{answers: map[string][]answer{"ps": {{}, running}}}
	dt.c = &Client{Runner: dt.f, StateDir: t.TempDir(), DataDir: t.TempDir(), StateRoot: dt.root}
	if err := dt.c.PrepareDaemon(spec.Name); err != nil {
		t.Fatal(err)
	}
	ecos, err := Ecosystems(HostConfig{})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		dt.done <- dt.c.RunDaemon(context.Background(), Daemon{Name: spec.Name, Key: testKey, Grace: grace, Start: dt.start, Ecosystems: ecos})
	}()
	if err := dt.c.WaitDaemon(context.Background(), spec.Name, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return dt
}

// start is the daemon's Start: the box is made on the first call, and each
// call starts a new executor.
func (dt *daemonTest) start(ctx context.Context, _ Request) (Hosted, error) {
	dt.mu.Lock()
	dt.starts++
	first := dt.starts == 1
	dt.mu.Unlock()
	if first {
		if _, err := dt.c.Ensure(ctx, dt.spec); err != nil {
			return Hosted{}, err
		}
	}
	return Hosted{Child: newHandshakeChild(), Info: map[string]string{"name": dt.spec.Name}}, nil
}

// token is the box's reattach token, as its state directory holds it.
func (dt *daemonTest) token() string {
	dt.t.Helper()
	raw, err := os.ReadFile(filepath.Join(dt.root, dt.spec.Name, tokenName))
	if err != nil {
		dt.t.Fatal(err)
	}
	return string(raw)
}

// wait is the daemon's end, which must come.
func (dt *daemonTest) wait() error {
	dt.t.Helper()
	select {
	case err := <-dt.done:
		return err
	case <-time.After(10 * time.Second):
		dt.t.Fatal("the daemon did not finish")
		return nil
	}
}

// result is the box's result.json.
func (dt *daemonTest) result() Result {
	dt.t.Helper()
	raw, err := os.ReadFile(filepath.Join(dt.root, dt.spec.Name, resultName))
	if err != nil {
		dt.t.Fatal(err)
	}
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		dt.t.Fatal(err)
	}
	return r
}

// peer is a client of the daemon's socket, and the answers it reads.
type peer struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
}

// dial connects to the daemon's socket.
func (dt *daemonTest) dial() *peer {
	dt.t.Helper()
	conn, err := net.Dial("unix", filepath.Join(dt.root, dt.spec.Name, sockName))
	if err != nil {
		dt.t.Fatal(err)
	}
	dt.t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	return &peer{t: dt.t, conn: conn, br: bufio.NewReader(conn)}
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := p.conn.Write([]byte(line)); err != nil {
		p.t.Fatal(err)
	}
}

// answer reads the next line the daemon sends.
func (p *peer) answer() string {
	p.t.Helper()
	line, err := p.br.ReadString('\n')
	if err != nil {
		p.t.Fatalf("no answer: %v", err)
	}
	return line
}

func (p *peer) hangUp() { p.conn.Close() }

// handshakeLine is an initialize whose capability under testKey has the
// members given.
func handshakeLine(id string, members map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"experimental": map[string]any{testKey: members}}}})
	return string(b) + "\n"
}

// finishLine is a finish request, its params the attachment.
func finishLine(id string, a Attachment) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": MethodFinish, "params": a})
	return string(b) + "\n"
}

// fetchLine is a fetch request of method with the params p.
func fetchLine(id, method string, p FetchParams) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": p})
	return string(b) + "\n"
}

// daemonAnswer is a handshake's answer, as far as the tests read it.
type daemonAnswer struct {
	Result struct {
		Capabilities struct {
			Experimental map[string]struct {
				Box    json.RawMessage `json:"box"`
				Attach *Attachment     `json:"attach"`
			} `json:"experimental"`
		} `json:"capabilities"`
	} `json:"result"`
}

// A box daemon's first session, the box serve that started it, needs no
// token, makes the box, and is answered with the box's attachment. A later
// session with the token joins that box; one with another token, and a
// second daemon for the box, are refused. A finish with the token removes
// the box, writes its result, and answers it.
func TestDaemonSessions(t *testing.T) {
	dt := newDaemonTest(t, time.Hour)
	name := dt.spec.Name
	att := Attachment{Box: name, Token: dt.token()}

	first := dt.dial()
	first.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
	var got daemonAnswer
	if err := json.Unmarshal([]byte(first.answer()), &got); err != nil {
		t.Fatal(err)
	}
	member := got.Result.Capabilities.Experimental[testKey]
	if member.Attach == nil || *member.Attach != att {
		t.Errorf("the first session is answered with attachment %v, want %v", member.Attach, att)
	}
	if !strings.Contains(string(member.Box), name) {
		t.Errorf("the answer's box is %s, want the box's own description beside the attachment", member.Box)
	}
	first.hangUp()

	joined := dt.dial()
	joined.send(handshakeLine("2", map[string]any{"maxReadBytes": 1024, "attach": att}))
	if line := joined.answer(); !strings.Contains(line, `"result"`) {
		t.Errorf("a session with the token is answered %s, want the box's answer", line)
	}
	joined.hangUp()

	wrong := dt.dial()
	wrong.send(handshakeLine("3", map[string]any{"maxReadBytes": 1024, "attach": Attachment{Box: name, Token: "nope"}}))
	if line := wrong.answer(); !strings.Contains(line, `"error"`) || !strings.Contains(line, "token") {
		t.Errorf("a session with another token is answered %s, want a refusal", line)
	}

	if err := dt.c.RunDaemon(context.Background(), Daemon{Name: name, Key: testKey, Grace: time.Hour}); err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Errorf("a second daemon for the box: %v, want its lock held by the first", err)
	}

	fin := dt.dial()
	fin.send(finishLine("4", att))
	var answered struct {
		Result Result `json:"result"`
	}
	if err := json.Unmarshal([]byte(fin.answer()), &answered); err != nil || !answered.Result.Removed || answered.Result.Box != name {
		t.Errorf("finish is answered %+v (%v), want the box removed", answered.Result, err)
	}
	if err := dt.wait(); err != nil {
		t.Fatalf("the daemon: %v", err)
	}
	if r := dt.result(); !r.Removed || r.Box != name || r.Finished == "" {
		t.Errorf("the result is %+v, want the box removed and its finish time", r)
	}
	if _, err := os.Stat(filepath.Join(dt.root, name, sockName)); !os.IsNotExist(err) {
		t.Errorf("the socket is still there after finish: %v", err)
	}
	var runs, removes int
	for _, c := range dt.f.calls {
		if c[0] == "run" && slices.Contains(c, name) {
			runs++
		}
		if c[0] == "rm" && c[len(c)-1] == name {
			removes++
		}
	}
	if runs != 1 {
		t.Errorf("the box was made %d times, want once: the joined session reused it", runs)
	}
	if removes == 0 {
		t.Errorf("the box was not removed: %q", dt.f.calls)
	}
	if dt.starts != 2 {
		t.Errorf("the box started %d sessions, want 2 (the wrong token and the finish start none)", dt.starts)
	}
}

// With no session connected the box is finished when the grace period
// expires; a session that connects within it cancels that.
func TestDaemonGrace(t *testing.T) {
	t.Run("finished after the grace with no session", func(t *testing.T) {
		dt := newDaemonTest(t, 300*time.Millisecond)
		p := dt.dial()
		p.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
		p.answer()
		p.hangUp()
		if err := dt.wait(); err != nil {
			t.Fatalf("the daemon: %v", err)
		}
		if r := dt.result(); !r.Removed {
			t.Errorf("the result is %+v, want the box removed", r)
		}
	})
	t.Run("a session within the grace cancels it", func(t *testing.T) {
		dt := newDaemonTest(t, 300*time.Millisecond)
		att := Attachment{Box: dt.spec.Name, Token: dt.token()}
		p := dt.dial()
		p.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
		p.answer()
		p.hangUp()
		q := dt.dial()
		q.send(handshakeLine("2", map[string]any{"maxReadBytes": 1024, "attach": att}))
		q.answer()
		select {
		case err := <-dt.done:
			t.Fatalf("the box was finished while a session was connected: %v", err)
		case <-time.After(time.Second):
		}
		q.hangUp()
		if err := dt.wait(); err != nil {
			t.Fatalf("the daemon: %v", err)
		}
		if r := dt.result(); !r.Removed {
			t.Errorf("the result is %+v, want the box removed once the session left", r)
		}
	})
}

// A daemon sweeps the state root when its box is made: a directory whose
// lock is free is a dead daemon's, its box is removed and its directory
// goes, except a result, which stays alone. A held lock is a live daemon's,
// and a directory that is no box's is no concern of the sweep.
func TestDaemonSweep(t *testing.T) {
	dt := newDaemonTest(t, time.Hour)
	name := dt.spec.Name
	gone := filepath.Join(dt.root, "dax-app-12345678-0a0b0c0d")
	held := filepath.Join(dt.root, "dax-app-12345678-1111aaaa")
	done := filepath.Join(dt.root, "dax-app-12345678-2222bbbb")
	other := filepath.Join(dt.root, "scratch")
	for _, d := range []string{gone, held, done, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, lockName), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{tokenName, sockName} {
		if err := os.WriteFile(filepath.Join(done, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(done, resultName), []byte(`{"box":"x","removed":true,"branches":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	heldLock, err := os.OpenFile(filepath.Join(held, lockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer heldLock.Close()
	if !lockNow(heldLock) {
		t.Fatal("the test could not hold a lock")
	}

	p := dt.dial()
	p.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
	p.answer()
	p.hangUp()
	fin := dt.dial()
	fin.send(finishLine("2", Attachment{Box: name, Token: dt.token()}))
	fin.answer()
	if err := dt.wait(); err != nil {
		t.Fatalf("the daemon: %v", err)
	}

	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("the dead daemon's directory is still there: %v", err)
	}
	if !slices.ContainsFunc(dt.f.calls, func(c []string) bool {
		return c[0] == "rm" && c[len(c)-1] == filepath.Base(gone)
	}) {
		t.Errorf("the dead daemon's box was not removed: %q", dt.f.calls)
	}
	if _, err := os.Stat(filepath.Join(held, lockName)); err != nil {
		t.Errorf("the live daemon's directory was touched: %v", err)
	}
	entries, err := os.ReadDir(done)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != resultName {
		t.Errorf("the finished daemon's directory holds %v, want its result alone", entries)
	}
	if _, err := os.Stat(filepath.Join(other, lockName)); err != nil {
		t.Errorf("a directory that is no box's was touched: %v", err)
	}
}

// A box serve that reattaches to a box with no daemon is told the box is
// gone, or that it was finished and when; a finish with the result is
// answered with it, and a fetch is refused, never answered with the result.
// A name that is no box's is refused.
func TestReattachWithoutDaemon(t *testing.T) {
	const name = "dax-app-12345678-1a2b3c4d"
	const result = `{"box":"` + name + `","finished":"2026-12-12T01:02:03Z","removed":true,"branches":[]}`
	for _, tc := range []struct {
		name    string
		box     string
		result  string // the box's result.json, when it has one
		finish  bool
		fetch   string // the fetch method, when the message is a fetch
		want    string // in the refusal, or in the answer
		refused bool
	}{
		{name: "a box with no state is gone", box: name, want: "is gone", refused: true},
		{name: "a box whose result is there was finished", box: name, result: result, want: "was finished (2026-12-12T01:02:03Z)", refused: true},
		{name: "a finish with the result is answered with it", box: name, result: result, finish: true, want: `"removed":true`},
		{name: "a finish with no box is gone", box: name, finish: true, want: "is gone", refused: true},
		{name: "a fetch run with no box is gone", box: name, fetch: MethodFetchRun, want: "is gone", refused: true},
		{name: "a fetch run of a finished box is refused, not answered with the result", box: name, result: result, fetch: MethodFetchRun, want: "was finished (2026-12-12T01:02:03Z)", refused: true},
		{name: "a fetch drop of a finished box is refused", box: name, result: result, fetch: MethodFetchDrop, want: "was finished", refused: true},
		{name: "a name with a slash is refused", box: "dax-app/../x", want: "is not a box's name", refused: true},
		{name: "a name with dots is refused", box: "dax-app-..x", want: "is not a box's name", refused: true},
		{name: "a name that is no box is refused", box: "../x", want: "is not a box's name", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{StateRoot: t.TempDir()}
			if tc.result != "" {
				dir := filepath.Join(c.StateRoot, tc.box)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, resultName), []byte(tc.result), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			att := Attachment{Box: tc.box, Token: "00"}
			line := handshakeLine("7", map[string]any{"attach": att})
			if tc.finish {
				line = finishLine("7", att)
			}
			if tc.fetch != "" {
				line = fetchLine("7", tc.fetch, FetchParams{Box: tc.box, Token: "00", ID: "0123456789abcdef"})
			}
			first, err := ParseFirst([]byte(line), testKey)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = c.Reattach(first, []byte(line), bufio.NewReader(strings.NewReader("")), &out)
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("Reattach = %v, want a refusal with %q", err, tc.want)
				}
				if !strings.Contains(out.String(), `"error"`) || !strings.Contains(out.String(), tc.want) {
					t.Errorf("the answer is %q, want a refusal with %q", out.String(), tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("the answer is %q, want it to have %q", out.String(), tc.want)
			}
		})
	}
}

// FinishDaemon asks a live daemon to finish its box: the daemon's answer is
// its result, the box is removed and the daemon ends. A token that is not
// the box's is refused, and the daemon goes on until the box's own token
// asks.
func TestFinishDaemon(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token string // the token the state directory holds when asked; "" is the box's own
		err   string // what the refusal names, "" for none
	}{
		{name: "a live daemon finishes its box"},
		{name: "another token is refused", token: "00", err: "the token is not the box's"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dt := newDaemonTest(t, time.Hour)
			name := dt.spec.Name
			own := dt.token()
			p := dt.dial()
			p.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
			p.answer()
			p.hangUp()
			tokenFile := filepath.Join(dt.root, name, tokenName)
			if tc.token != "" {
				if err := os.WriteFile(tokenFile, []byte(tc.token), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res, live, err := dt.c.FinishDaemon(ctx, name)
			if !live {
				t.Fatalf("FinishDaemon: no live daemon, but one holds the box's socket (err %v)", err)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("FinishDaemon error = %v, want one naming %q", err, tc.err)
				}
				if err := os.WriteFile(tokenFile, []byte(own), 0o600); err != nil {
					t.Fatal(err)
				}
				res, live, err = dt.c.FinishDaemon(ctx, name)
				if !live || err != nil {
					t.Fatalf("FinishDaemon with the box's token = live %t, %v; want live and no error", live, err)
				}
			} else if err != nil {
				t.Fatalf("FinishDaemon: %v", err)
			}
			if !res.Removed || res.Box != name || res.Finished == "" {
				t.Errorf("FinishDaemon's result = %+v, want the box removed and its finish time", res)
			}
			if res.Branches == nil {
				t.Errorf("FinishDaemon's result has no branches list; want an empty one")
			}
			if err := dt.wait(); err != nil {
				t.Fatalf("the daemon: %v", err)
			}
			if got := dt.result(); got.Finished != res.Finished || got.Removed != res.Removed || got.Box != res.Box {
				t.Errorf("the result file is %+v, want the answer %+v", got, res)
			}
		})
	}
}

// With no daemon for the box there is nothing to ask: no state directory, a
// token and no socket, a socket that nobody accepts on, or an empty token.
// Each is live false and no error. A name that is no box's is an error.
func TestFinishDaemonNoDaemon(t *testing.T) {
	const name = "dax-app-12345678-1a2b3c4d"
	writeToken := func(dir, body string) error {
		return os.WriteFile(filepath.Join(dir, tokenName), []byte(body), 0o600)
	}
	for _, tc := range []struct {
		name  string
		box   string                 // the box asked for, when not name
		setup func(dir string) error // the state directory as the case has it; nil for none
		err   bool                   // an error, rather than no daemon
	}{
		{name: "no state directory"},
		{name: "a token and no socket", setup: func(dir string) error { return writeToken(dir, "ab") }},
		{name: "a socket nobody accepts on", setup: func(dir string) error {
			if err := writeToken(dir, "ab"); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, sockName), nil, 0o600)
		}},
		{name: "an empty token", setup: func(dir string) error { return writeToken(dir, "\n") }},
		{name: "a name that is no box's", box: "../x", err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{StateRoot: t.TempDir()}
			if tc.setup != nil {
				dir := filepath.Join(c.StateRoot, name)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := tc.setup(dir); err != nil {
					t.Fatal(err)
				}
			}
			box := name
			if tc.box != "" {
				box = tc.box
			}
			res, live, err := c.FinishDaemon(context.Background(), box)
			if live || (err != nil) != tc.err {
				t.Fatalf("FinishDaemon = %+v, live %t, %v; want live false, an error %t", res, live, err, tc.err)
			}
		})
	}
}

// A box daemon answers box_fetch's requests with the box's token: another
// token is refused, a drop with the box's answers an empty object, and a
// prepare of an ecosystem that is no entry answers an error naming it. The
// finish that follows still removes the box.
func TestDaemonFetch(t *testing.T) {
	dt := newDaemonTest(t, time.Hour)
	name := dt.spec.Name
	att := Attachment{Box: name, Token: dt.token()}
	first := dt.dial()
	first.send(handshakeLine("1", map[string]any{"maxReadBytes": 1024}))
	first.answer()
	first.hangUp()
	// A prepare reads the box's manifest first; the first session's start does
	// not write one into this state root, so the test writes the box's own.
	if err := WriteManifest(filepath.Join(dt.root, name), Manifest{Box: name}); err != nil {
		t.Fatal(err)
	}

	const id = "0123456789abcdef"
	for _, tc := range []struct {
		name string
		line string
		want string // in the answer
		err  bool   // the answer is an error
	}{
		{name: "another token is refused", line: fetchLine("2", MethodFetchDrop, FetchParams{Box: name, Token: "nope", ID: id}), want: "the token is not the box's", err: true},
		{name: "a drop with the box's token answers an empty object", line: fetchLine("3", MethodFetchDrop, FetchParams{Box: name, Token: att.Token, ID: id}), want: `"result":{}`},
		{name: "a prepare of no ecosystem answers an error naming it", line: fetchLine("4", MethodFetchPrepare, FetchParams{Box: name, Token: att.Token, Request: &FetchRequest{Ecosystem: "nope", Dir: "/work"}}), want: `\"nope\"`, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := dt.dial()
			p.send(tc.line)
			got := p.answer()
			if !strings.Contains(got, tc.want) || strings.Contains(got, `"error"`) != tc.err {
				t.Errorf("the answer is %s, want one with %s (an error %t)", got, tc.want, tc.err)
			}
		})
	}

	fin := dt.dial()
	fin.send(finishLine("5", att))
	// The written manifest does not say how the box ran, so the finish's
	// result says what it could not do; the test checks only that it answers.
	if line := fin.answer(); !strings.Contains(line, `"result"`) || !strings.Contains(line, name) {
		t.Errorf("finish is answered %s, want its result", line)
	}
	if err := dt.wait(); err != nil {
		t.Fatalf("the daemon: %v", err)
	}
}

// A finish waits for a fetch that runs before it removes the box: the box's
// clones and containers are the fetch's, and the result is written once the
// fetch has ended.
func TestFinishWaitsForAFetch(t *testing.T) {
	const name = "dax-app-12345678-1a2b3c4d"
	root := t.TempDir()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, sockName))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := &owner{
		c:   &Client{Runner: &fake{}, StateRoot: root, StateDir: t.TempDir(), DataDir: t.TempDir()},
		d:   Daemon{Name: name, Key: testKey, Grace: time.Hour, Log: func(string) {}},
		ctx: ctx, cancel: cancel, dir: dir, token: "00", ln: ln,
		conns: map[net.Conn]bool{}, expired: make(chan int), finishes: make(chan finishReq, 1), stopped: make(chan struct{}),
	}
	o.fetching.Add(1) // a fetch in flight
	done := make(chan struct{})
	go func() {
		o.finish(nil)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("finish returned while a fetch was in flight")
	case <-time.After(200 * time.Millisecond):
	}
	o.fetching.Done()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("finish did not return once the fetch ended")
	}
	if _, err := os.Stat(filepath.Join(dir, resultName)); err != nil {
		t.Errorf("the result is not written: %v", err)
	}
}

// ParseFirst reads a session's first message: the attachment and the box
// request beside each other, a finish, a fetch request, and what it refuses
// to read.
func TestParseFirst(t *testing.T) {
	const att = `{"box":"dax-app-12345678-1a2b3c4d","token":"ab"}`
	const k = testKey
	const fid = `"0123456789abcdef"`
	for _, tc := range []struct {
		name   string
		line   string
		attach bool
		finish bool
		fetch  bool
		box    string // the profile of the box request, when there is one
		boxErr bool
		err    bool
	}{
		{name: "a fetch prepare", line: `{"jsonrpc":"2.0","id":3,"method":"` + MethodFetchPrepare + `","params":{"box":"dax-app-12345678-1a2b3c4d","token":"ab","request":{"ecosystem":"go","dir":"/work"}}}`, fetch: true},
		{name: "a fetch prepare with no request", line: `{"jsonrpc":"2.0","id":3,"method":"` + MethodFetchPrepare + `","params":` + att + `}`, err: true},
		{name: "a fetch run", line: `{"jsonrpc":"2.0","id":4,"method":"` + MethodFetchRun + `","params":{"box":"dax-app-12345678-1a2b3c4d","token":"ab","id":` + fid + `}}`, fetch: true},
		{name: "a fetch run with no id", line: `{"jsonrpc":"2.0","id":4,"method":"` + MethodFetchRun + `","params":` + att + `}`, err: true},
		{name: "a fetch drop", line: `{"jsonrpc":"2.0","id":5,"method":"` + MethodFetchDrop + `","params":{"box":"dax-app-12345678-1a2b3c4d","token":"ab","id":` + fid + `}}`, fetch: true},
		{name: "a fetch drop with no id", line: `{"jsonrpc":"2.0","id":5,"method":"` + MethodFetchDrop + `","params":` + att + `}`, err: true},
		{name: "a fetch drop whose params are no object", line: `{"jsonrpc":"2.0","id":5,"method":"` + MethodFetchDrop + `","params":"x"}`, err: true},
		{name: "an initialize's attachment", line: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + k + `":{"attach":` + att + `}}}}}`, attach: true},
		{name: "a discover's attachment, in its _meta", line: `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/clientCapabilities":{"experimental":{"` + k + `":{"attach":` + att + `}}}}}}`, attach: true},
		{name: "a finish", line: `{"jsonrpc":"2.0","id":2,"method":"dax/box.finish","params":` + att + `}`, finish: true},
		{name: "a box request", line: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + k + `":{"box":{"profile":"go"}}}}}}`, box: "go"},
		{name: "a box request that is no request", line: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + k + `":{"box":"go"}}}}}`, boxErr: true},
		{name: "an attachment that is no attachment", line: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + k + `":{"attach":"x"}}}}}`, err: true},
		{name: "a finish with no params", line: `{"jsonrpc":"2.0","id":2,"method":"dax/box.finish","params":"x"}`, err: true},
		{name: "not JSON", line: "hello", err: true},
		{name: "a request that is no handshake", line: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := ParseFirst([]byte(tc.line), testKey)
			if (err != nil) != tc.err {
				t.Fatalf("ParseFirst = %v, want an error %t", err, tc.err)
			}
			if tc.err {
				return
			}
			if (f.Attach != nil) != tc.attach || (f.Finish != nil) != tc.finish || (f.Fetch != nil) != tc.fetch {
				t.Errorf("attach %v, finish %v, fetch %v; want attach %t, finish %t, fetch %t", f.Attach, f.Finish, f.Fetch, tc.attach, tc.finish, tc.fetch)
			}
			if tc.attach && f.Attach.Token != "ab" {
				t.Errorf("the attachment is %+v, want its token", f.Attach)
			}
			if got := f.Box != nil; got != (tc.box != "") {
				t.Errorf("the box request is %v, want one: %t", f.Box, tc.box != "")
			}
			if f.Box != nil && f.Box.Profile != tc.box {
				t.Errorf("the box request's profile is %q, want %q", f.Box.Profile, tc.box)
			}
			if (f.BoxErr != nil) != tc.boxErr {
				t.Errorf("box error %v, want one: %t", f.BoxErr, tc.boxErr)
			}
		})
	}
}

// The handshake's answer gains the box's description under the capability
// key as "box", and its attachment as "attach", beside it and not inside
// it; each is there only when the relay has it.
func TestRewriteAttach(t *testing.T) {
	att := Attachment{Box: "dax-app-12345678-1a2b3c4d", Token: "ab"}
	attJSON, _ := json.Marshal(att)
	info := json.RawMessage(`{"name":"x"}`)
	for _, tc := range []struct {
		name   string
		info   json.RawMessage
		attach json.RawMessage
	}{
		{name: "both", info: info, attach: attJSON},
		{name: "the attachment alone", attach: attJSON},
		{name: "the description alone", info: info},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rl := &relay{key: testKey, info: tc.info, attach: tc.attach, handshake: map[string]bool{"1": true}}
			line := []byte(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"experimental":{"` + testKey + `":{"maxReadBytes":1024}}}}}` + "\n")
			var got struct {
				Result struct {
					Capabilities struct {
						Experimental map[string]map[string]json.RawMessage `json:"experimental"`
					} `json:"capabilities"`
				} `json:"result"`
			}
			if err := json.Unmarshal(rl.rewrite(line), &got); err != nil {
				t.Fatal(err)
			}
			member := got.Result.Capabilities.Experimental[testKey]
			if _, ok := member["maxReadBytes"]; !ok {
				t.Errorf("the member lost its own fields: %s", member)
			}
			if _, ok := member["box"]; ok != (tc.info != nil) {
				t.Errorf("box is %s, want it %t", member["box"], tc.info != nil)
			}
			if tc.info != nil && string(member["box"]) != string(info) {
				t.Errorf("box is %s, want %s", member["box"], info)
			}
			if _, ok := member["attach"]; ok != (tc.attach != nil) {
				t.Errorf("attach is %s, want it %t", member["attach"], tc.attach != nil)
			}
			if tc.attach != nil && string(member["attach"]) != string(attJSON) {
				t.Errorf("attach is %s, want %s", member["attach"], attJSON)
			}
		})
	}
}

// process_grace is a duration above zero; the default is 30 minutes.
func TestProcessGrace(t *testing.T) {
	for _, tc := range []struct {
		grace string
		want  time.Duration
		err   bool
	}{
		{grace: "", want: 30 * time.Minute},
		{grace: "5m", want: 5 * time.Minute},
		{grace: "100ms", want: 100 * time.Millisecond},
		{grace: "soon", err: true},
		{grace: "0s", err: true},
		{grace: "-1m", err: true},
	} {
		h := HostConfig{ProcessGrace: tc.grace}
		err := h.Check()
		if (err != nil) != tc.err {
			t.Errorf("process_grace %q: Check = %v, want an error %t", tc.grace, err, tc.err)
		}
		if !tc.err && h.Grace() != tc.want {
			t.Errorf("process_grace %q: Grace = %v, want %v", tc.grace, h.Grace(), tc.want)
		}
	}
}

// A box's name is NameFor's characters after dax-, with no path in it.
func TestValidBoxName(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"dax-app-12345678-1a2b3c4d", true},
		{"dax-my.app_2-12345678", true},
		{"dax-app/../x", false},
		{"dax-app..x", false},
		{"../x", false},
		{"dax-App", false},
		{"", false},
		{"scratch", false},
	} {
		if got := validBoxName(tc.name); got != tc.ok {
			t.Errorf("validBoxName(%q) = %t, want %t", tc.name, got, tc.ok)
		}
	}
}

// Each box's state directory is private, and its token is 32 random bytes
// in hex, kept private too.
func TestPrepareDaemonPrivate(t *testing.T) {
	c := &Client{StateRoot: t.TempDir()}
	const name = "dax-app-12345678-1a2b3c4d"
	if err := c.PrepareDaemon(name); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.StateRoot, name)
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the state directory = %v (%v), want mode 0700", fi, err)
	}
	fi, err := os.Stat(filepath.Join(dir, tokenName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the token = %v (%v), want mode 0600", fi, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, tokenName))
	if err != nil || len(raw) != 64 {
		t.Errorf("the token is %q (%v), want 64 hex digits", raw, err)
	}
	if err := c.PrepareDaemon("../x"); err == nil {
		t.Error("a name that is no box's was prepared")
	}
}

// The state root is StateRoot when set, else dax's box directory under
// $XDG_STATE_HOME when that is absolute, else under ~/.local/state.
func TestStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := t.TempDir()
	for _, tc := range []struct {
		name, env, root string
		want            string
	}{
		{name: "StateRoot wins", root: "/tmp/given", env: xdg, want: "/tmp/given"},
		{name: "XDG_STATE_HOME", env: xdg, want: filepath.Join(xdg, "dax", "box")},
		{name: "a relative XDG_STATE_HOME is ignored", env: "relative", want: filepath.Join(home, ".local", "state", "dax", "box")},
		{name: "unset", want: filepath.Join(home, ".local", "state", "dax", "box")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", tc.env)
			got, err := (&Client{StateRoot: tc.root}).stateRoot()
			if err != nil || got != tc.want {
				t.Errorf("stateRoot = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}
