package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// request is one request the fake herdr took.
type request struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// fakeHerdr is a herdr socket in a temporary directory that answers one
// request a connection, as herdr does, and keeps what it was sent.
type fakeHerdr struct {
	path string
	// answer is the line it answers with for a request's id; nil answers
	// with a result.
	answer func(id string) string
	mu     sync.Mutex
	got    []request
}

func newFake(t *testing.T) *fakeHerdr {
	t.Helper()
	// A unix socket's path is short on some systems: keep it in a short
	// directory.
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeHerdr{path: filepath.Join(dir, "h.sock")}
	l, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeHerdr) serve(c net.Conn) {
	defer c.Close()
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return
	}
	var r struct {
		ID string `json:"id"`
		request
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return
	}
	f.mu.Lock()
	f.got = append(f.got, r.request)
	answer := f.answer
	f.mu.Unlock()
	out := `{"id":"` + r.ID + `","result":{"type":"ok"}}`
	if answer != nil {
		out = answer(r.ID)
	}
	c.Write([]byte(out + "\n"))
}

func (f *fakeHerdr) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.got...)
}

func TestFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string // the socket; "" for no client
	}{
		{"outside a pane", map[string]string{"HERDR_SOCKET_PATH": "/s"}, ""},
		{"named socket", map[string]string{"HERDR_PANE_ID": "w1:p1", "HERDR_SOCKET_PATH": "/s", "HOME": "/h"}, "/s"},
		{"xdg config", map[string]string{"HERDR_PANE_ID": "w1:p1", "XDG_CONFIG_HOME": "/x", "HOME": "/h"}, "/x/herdr/herdr.sock"},
		{"home", map[string]string{"HERDR_PANE_ID": "w1:p1", "HOME": "/h"}, "/h/.config/herdr/herdr.sock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := FromEnv(func(k string) string { return tc.env[k] }, "dax", nil)
			if tc.want == "" {
				if c != nil {
					t.Fatalf("client %+v, want none", c)
				}
				return
			}
			if c == nil || c.socket != tc.want || c.Pane() != "w1:p1" {
				t.Fatalf("client %+v, want socket %s", c, tc.want)
			}
		})
	}
}

func TestRequests(t *testing.T) {
	f := newFake(t)
	c := New("w1:p1", f.path, "dax", nil)
	ctx := context.Background()
	steps := []func() error{
		func() error {
			return c.ReportAgent(ctx, Agent{State: Working, SessionID: "s1", Resume: []string{"dax", "--resume", "s1"}})
		},
		func() error { return c.ReportAgent(ctx, Agent{State: Blocked, Message: "a permission waits"}) },
		func() error { return c.ReportTitle(ctx, "fix the build") },
		func() error { return c.ReportTitle(ctx, "") },
		func() error { return c.Notify(ctx, "cache", "expired", SoundRequest) },
		func() error { return c.Release(ctx) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	got := f.requests()
	want := []struct {
		method string
		params map[string]any
	}{
		{"pane.report_agent", map[string]any{"pane_id": "w1:p1", "source": "custom:dax", "agent": "dax", "state": "working", "agent_session_id": "s1", "resume_argv": []any{"dax", "--resume", "s1"}}},
		{"pane.report_agent", map[string]any{"pane_id": "w1:p1", "source": "custom:dax", "agent": "dax", "state": "blocked", "message": "a permission waits"}},
		{"pane.report_metadata", map[string]any{"pane_id": "w1:p1", "source": "custom:dax", "agent": "dax", "title": "fix the build"}},
		{"pane.report_metadata", map[string]any{"pane_id": "w1:p1", "source": "custom:dax", "agent": "dax", "clear_title": true}},
		{"notification.show", map[string]any{"title": "cache", "body": "expired", "sound": "request"}},
		{"pane.release_agent", map[string]any{"pane_id": "w1:p1", "source": "custom:dax", "agent": "dax"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d requests, want %d: %+v", len(got), len(want), got)
	}
	var last float64
	for i, w := range want {
		g := got[i]
		if g.Method != w.method {
			t.Errorf("request %d: method %s, want %s", i, g.Method, w.method)
		}
		if seq, ok := g.Params["seq"].(float64); ok {
			if seq <= last {
				t.Errorf("request %d: seq %v not above %v", i, seq, last)
			}
			last = seq
			delete(g.Params, "seq")
		} else if w.method != "notification.show" {
			t.Errorf("request %d: no seq", i)
		}
		gj, _ := json.Marshal(g.Params)
		wj, _ := json.Marshal(w.params)
		if string(gj) != string(wj) {
			t.Errorf("request %d: params %s, want %s", i, gj, wj)
		}
	}
}

func TestFailuresWarnOnceAndReturn(t *testing.T) {
	f := newFake(t)
	f.answer = func(id string) string { return `{"id":"` + id + `","error":{"code":"bad","message":"no such pane"}}` }
	for _, tc := range []struct {
		name, path string
		want       string
	}{
		{"missing socket", filepath.Join(t.TempDir(), "none.sock"), "herdr:"},
		{"error answer", f.path, "no such pane"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var warned []error
			c := New("w1:p1", tc.path, "dax", func(err error) { warned = append(warned, err) })
			for range 3 {
				err := c.ReportAgent(context.Background(), Agent{State: Idle})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err %v, want %q", err, tc.want)
				}
			}
			if len(warned) != 1 {
				t.Fatalf("warned %d times, want once: %v", len(warned), warned)
			}
		})
	}
}

func TestSilentSocketIsBounded(t *testing.T) {
	dir, _ := filepath.Abs(t.TempDir())
	path := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// It takes the request and never answers.
	held := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			held <- c
		}
	}()
	defer func() {
		select {
		case c := <-held:
			c.Close()
		default:
		}
	}()
	c := New("w1:p1", path, "dax", nil)
	c.timeout = 50 * time.Millisecond
	start := time.Now()
	err = c.ReportAgent(context.Background(), Agent{State: Idle})
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("err %v, want a timeout", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}
