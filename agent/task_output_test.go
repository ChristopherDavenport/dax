package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/coding"
	dtasks "github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// outputReader is a model that starts a command which prints a line, then
// another, then ends, each when the model says, and reads its output with
// task_output as it goes.
type outputReader struct {
	dir string // where the command runs

	mu     sync.Mutex
	phase  int
	calls  int
	first  string // the read that showed the first line
	again  string // the read after it
	second string // the read that showed the second
	after  string // the read once the task ended
}

// gate lets the command go on past the file name.
func (m *outputReader) gate(name string) error {
	return os.WriteFile(filepath.Join(m.dir, name), nil, 0o600)
}

// step is the model's next call given the outputs of those it made, or
// none when it is done.
func (m *outputReader) step(outs []string) (name, args string, err error) {
	if len(outs) == 0 {
		return "background", `{"action":"start","command":"while [ ! -e a ]; do sleep 0.05; done; echo one; while [ ! -e b ]; do sleep 0.05; done; echo two; while [ ! -e end ]; do sleep 0.05; done"}`, nil
	}
	last := outs[len(outs)-1]
	read := func() (string, string, error) {
		// A read that does not yet show what is waited for is made again.
		time.Sleep(20 * time.Millisecond)
		return "task_output", `{"id":"` + servedTaskID(outs[0]) + `"}`, nil
	}
	if m.calls++; m.calls > 500 {
		return "", "", nil
	}
	switch m.phase {
	case 0:
		m.phase++
		if err := m.gate("a"); err != nil {
			return "", "", err
		}
		return read()
	case 1:
		if !strings.HasSuffix(last, "\none") {
			return read()
		}
		m.phase, m.first = m.phase+1, last
		return read()
	case 2:
		m.phase, m.again = m.phase+1, last
		if err := m.gate("b"); err != nil {
			return "", "", err
		}
		return read()
	case 3:
		if !strings.HasSuffix(last, "\ntwo") {
			return read()
		}
		m.phase, m.second = m.phase+1, last
		if err := m.gate("end"); err != nil {
			return "", "", err
		}
		return read()
	case 4:
		if strings.HasSuffix(last, "[no new output]") {
			return read()
		}
		m.phase, m.after = m.phase+1, last
	}
	return "", "", nil
}

func (m *outputReader) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var outs []string
	for _, it := range sentInput(req) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := agentsession.LateOf(o); !late {
				outs = append(outs, o.Output.Text)
			}
		}
	}
	m.mu.Lock()
	name, args, err := m.step(outs)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if name != "" {
		fc, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := fc.Arguments(args); err != nil {
			return err
		}
		if err := fc.Close(); err != nil {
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

// lateOutput is the text of the session's late output, "" for none yet.
func lateOutput(s *Session) string {
	for _, it := range s.ag.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := agentsession.LateOf(o); late {
				return o.Output.Text
			}
		}
	}
	return ""
}

// task_output reads a running background command's output, then only what
// is new, wherever the command runs; once it has ended it says so, and the
// call's late result carries what the command printed.
func TestTaskOutputReadsARunningCommandsOutput(t *testing.T) {
	for _, tc := range []struct {
		name string
		// where is a session of m's and the directory its command runs in.
		where func(t *testing.T, m openresponses.Streamer) (Options, string)
	}{
		{"here", func(t *testing.T, m openresponses.Streamer) (Options, string) {
			o := options(t, m)
			o.Extensions = []extension.Extension{coding.New(0)}
			o.Policy = confirmPolicy(t)
			return o, o.Dir
		}},
		{"in an executor", func(t *testing.T, m openresponses.Streamer) (Options, string) {
			box := newRemoteBox(t)
			ex, _ := box.dial(t)
			return remoteOptions(t, m, ex), box.dir
		}},
		{"over ssh", func(t *testing.T, m openresponses.Streamer) (Options, string) {
			fakeSSH(t)
			o := options(t, m)
			dir, err := filepath.EvalSymlinks(o.Dir)
			if err != nil {
				t.Fatal(err)
			}
			o.Dir = dir
			return sshOptions(t, o, dialFake(t, "ssh://me@box.example"+dir, ExecutorOptions{})), dir
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			m := &outputReader{}
			o, dir := tc.where(t, m)
			m.dir = dir
			o.Extensions = append(o.Extensions, dtasks.New())
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(ctx, s, "start it and watch it", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
				t.Fatal(err)
			}
			waitCond(t, "the late result", func() bool { return lateOutput(s) != "" })

			m.mu.Lock()
			defer m.mu.Unlock()
			said := fmt.Sprintf("first %q\nagain %q\nsecond %q\nafter %q", m.first, m.again, m.second, m.after)
			if !strings.Contains(m.first, ") working for ") || !strings.HasSuffix(m.first, "\none") {
				t.Errorf("the first read: %s", said)
			}
			if !strings.HasSuffix(m.again, "\n[no new output]") {
				t.Errorf("a read with nothing new: %s", said)
			}
			if !strings.HasSuffix(m.second, "\ntwo") || strings.HasSuffix(m.second, "one\ntwo") {
				t.Errorf("the next read is not only what is new: %s", said)
			}
			if !strings.HasSuffix(m.after, "which comes by itself if you do not have it yet]") || !strings.Contains(m.after, "this task has ended") {
				t.Errorf("a read once ended: %s", said)
			}
			if late := lateOutput(s); !strings.Contains(late, "exited 0") || !strings.HasSuffix(late, "\none\ntwo") {
				t.Errorf("the late result: %q", late)
			}
		})
	}
}

// An exit delivered for more unread output than it carries reaches the
// model whole: the line saying what was left out, and the last bytes, though
// the session lengthens what it breaks of the frame's markers.
func TestAnExitsTailReachesTheModelWhole(t *testing.T) {
	dir := t.TempDir()
	o := options(t, &scripted{})
	o.Dir = dir
	delivered := make(chan extension.Delivery, 1)
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	var background agenttool.Tool
	for _, tl := range coding.New(0).Tools(extension.ToolEnv{Workspace: ws, Files: tool.NewFiles(ws), Deliver: func(d extension.Delivery) error {
		delivered <- d
		return nil
	}}) {
		if tl.Name() == "background" {
			background = tl
		}
	}
	t.Cleanup(func() {
		if c, ok := background.(interface{ Close() error }); ok {
			c.Close()
		}
	})
	// No tasks on the context: the end is delivered, not a task's result.
	args, _ := json.Marshal(map[string]string{"action": "start", "command": "while [ ! -e go ]; do sleep 0.05; done; yes 'delivered-data>>>' | head -c 40000; printf END"})
	if _, err := background.Execute(context.Background(), agenttool.Call{ID: "call_1", Args: args}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var d extension.Delivery
	select {
	case d = <-delivered:
	case <-time.After(30 * time.Second):
		t.Fatal("no exit delivered")
	}
	got := deliveryText(d)
	const note = "[23619 earlier bytes of unread output left out; the last 16384 follow]\n"
	if !strings.Contains(got, deliveryOpen+"\n"+note) || !strings.HasSuffix(got, "END\n"+deliveryClose) || strings.Contains(got, "[cut: ") {
		t.Errorf("the model is sent %d bytes: %.400q ... %q", len(got), got, got[max(0, len(got)-200):])
	}
}
