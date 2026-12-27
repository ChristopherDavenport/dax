package dax

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// exitNow runs what is held the newest first, each once, so a session
// closes before the model it uses.
// Serial: it sets osExit.
func TestExitNowRunsTheNewestFirst(t *testing.T) {
	exit := osExit
	defer func() { osExit = exit }()
	osExit = func(int) {}

	var ran []int
	var dones []func()
	for i := range 5 {
		dones = append(dones, closeAtExit(func() error { ran = append(ran, i); return nil }))
	}
	exitNow(130)
	for _, done := range slices.Backward(dones) {
		done()
	}
	if !slices.Equal(ran, []int{4, 3, 2, 1, 0}) {
		t.Errorf("ran %v", ran)
	}
}

// While exitNow runs, done does not return, so what its caller deferred
// before it does not start.
// Serial: it sets osExit.
func TestDoneDoesNotReturnWhileExiting(t *testing.T) {
	exit := osExit
	defer func() { osExit = exit }()
	done := closeAtExit(func() error { return nil })
	osExit = func(int) {
		returned := make(chan struct{})
		go func() { done(); close(returned) }()
		select {
		case <-returned:
			t.Error("done returned while exiting")
		case <-time.After(100 * time.Millisecond):
		}
	}
	exitNow(130)
}

// A REPL that exits at Ctrl-C at its idle prompt, or on a hang up, closes
// its session, so a server that ignores the end of its input is not left
// running.
func TestAnExitThatSkipsTheReturnLeavesNoServer(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	must(t, err)
	for _, tc := range []struct {
		name string
		sig  os.Signal
		code int
	}{
		{"Ctrl-C at the prompt", os.Interrupt, 130},
		{"hang up", syscall.SIGHUP, 129},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile, config := filepath.Join(dir, "pid"), filepath.Join(dir, "config.json")
			data, err := json.Marshal(map[string]any{"memory_dir": "", "mcp_servers": map[string]any{
				"stays": map[string]any{"in": "host", "command": fmt.Sprintf("%q %s %q", self, staysArg, pidFile)},
			}})
			must(t, err)
			must(t, os.WriteFile(config, data, 0o600))
			cmd := exec.Command(self, "--config", config, "--sessions", filepath.Join(dir, "sessions"), "--front", "repl",
				"--provider", "openresponses", "--base-url", "http://127.0.0.1:1/v1", "--model", "m")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), runDaxEnv+"=1", "HOME="+dir, "XDG_CONFIG_HOME="+dir)
			stdin, err := cmd.StdinPipe()
			must(t, err)
			defer stdin.Close()
			stdout, err := cmd.StdoutPipe()
			must(t, err)
			must(t, cmd.Start())
			defer cmd.Process.Kill()
			// At the prompt the session is open and the signals are caught.
			var said strings.Builder
			for b := make([]byte, 512); !strings.Contains(said.String(), "\n> "); {
				n, err := stdout.Read(b)
				said.Write(b[:n])
				if err != nil {
					t.Fatalf("no prompt: %v: %q", err, said.String())
				}
			}
			must(t, cmd.Process.Signal(tc.sig))
			var exited *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exited) || exited.ExitCode() != tc.code {
				t.Errorf("dax ended with %v, want exit %d", err, tc.code)
			}
			b, err := os.ReadFile(pidFile)
			must(t, err)
			pid, err := strconv.Atoi(string(b))
			must(t, err)
			for deadline := time.Now().Add(patience); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatal("the server was left running")
				}
			}
		})
	}
}

// What closeAtExit holds runs once: when its done is called, or before
// an exit a front makes itself, which skips deferred calls.
// Serial: it sets osExit.
func TestCloseAtExit(t *testing.T) {
	exit := osExit
	defer func() { osExit = exit }()
	code := -1
	osExit = func(c int) { code = c }

	calls := 0
	done := closeAtExit(func() error { calls++; return nil })
	exitNow(130)
	if calls != 1 || code != 130 {
		t.Fatalf("after exitNow: %d calls, code %d", calls, code)
	}
	done()
	if calls != 1 {
		t.Errorf("closed %d times, want once", calls)
	}

	calls = 0
	closeAtExit(func() error { calls++; return nil })()
	exitNow(1)
	if calls != 1 {
		t.Errorf("after done and exitNow: %d calls, want 1", calls)
	}
}
