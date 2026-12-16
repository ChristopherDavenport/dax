package dax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/agent"
)

// workspaceMCPEnv, set in the environment of the test binary, makes it
// dax with the arguments it was given (TestMain), with an extension whose
// tool prints to standard output.
const workspaceMCPEnv = "DAX_TEST_WORKSPACE_MCP"

// asDax is the test binary run as `dax args...`.
func asDax(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append(os.Environ(), workspaceMCPEnv+"=1")
	return cmd
}

// dax workspace-mcp is workspace-mcp's command under dax's name and
// version, which is the version a copy of dax on a remote's PATH is matched
// by. It exits with the command's status, and what failed is said once.
func TestWorkspaceMCPCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	version := buildVersion(agent.Version)
	for _, tc := range []struct {
		name           string
		args           []string
		status         int
		stdout, stderr string
	}{
		{name: "version", args: []string{"version"}, stdout: "dax workspace-mcp " + version + "\n"},
		{name: "an unknown command", args: []string{"nonsense"}, status: 2, stderr: `dax workspace-mcp: unknown command "nonsense"`},
		{name: "a refused flag of serve", args: []string{"serve", "--max-read=-1"}, status: 2, stderr: "dax workspace-mcp serve: --max-read -1 is negative"},
		{name: "the egress proxy with no arguments it can serve", args: []string{"box", "egress", "--check", "127.0.0.1:1"}, status: 1, stderr: "dax workspace-mcp box egress:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := asDax(ctx, append([]string{"workspace-mcp"}, tc.args...)...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			status := 0
			var exit *exec.ExitError
			switch {
			case errors.As(err, &exit):
				status = exit.ExitCode()
			case err != nil:
				t.Fatal(err)
			}
			if status != tc.status {
				t.Errorf("status %d, want %d; stderr %q", status, tc.status, stderr.String())
			}
			if tc.stdout != "" && stdout.String() != tc.stdout {
				t.Errorf("stdout %q, want %q", stdout.String(), tc.stdout)
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("stderr %q, want %q", stderr.String(), tc.stderr)
			}
			if strings.Contains(stderr.String(), "exited") {
				t.Errorf("stderr says the status again: %q", stderr.String())
			}
		})
	}
}

// The command is not listed in dax's help.
func TestWorkspaceMCPIsHidden(t *testing.T) {
	root := newRootCmd(program{name: "dax"})
	for _, name := range []string{workspaceMCPWord, "execute"} {
		cmd, _, err := root.Find([]string{name})
		if err != nil || cmd.Name() != name {
			t.Fatalf("no %s command: %v", name, err)
		}
		if !cmd.Hidden {
			t.Errorf("%s is listed", name)
		}
	}
}

// `dax workspace-mcp serve` serves dax's sets over the directory, built at
// the read limit the session asks for, capped by --max-read as `dax
// execute` caps it by --max-read-bytes; its standard output carries MCP and
// nothing else; and a signal ends it and the processes it started.
func TestWorkspaceMCPServesTheSets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		asked int64
		want  string // the read tool's limit, in its description
	}{
		{name: "the server caps at the default", asked: 3 << 20, want: "Only the first 2048 KiB"},
		{name: "a ceiling over what the session asks", args: []string{"--max-read=4194304"}, asked: 3 << 20, want: "Only the first 3072 KiB"},
		{name: "a session that asks for less", asked: 1 << 20, want: "Only the first 1024 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			dir := t.TempDir()
			cmd := asDax(ctx, append([]string{"workspace-mcp", "serve", "--dir=" + dir, "--processes"}, tc.args...)...)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr, seen lockedBuffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cmd.Process.Kill()
				cmd.Wait()
			}()
			reader := struct {
				io.Reader
				io.Closer
			}{io.TeeReader(stdout, &seen), stdout}
			r, err := connect.Connect(ctx, &sdk.IOTransport{Reader: reader, Writer: stdin}, connect.ConnectOptions{Name: "dax", Version: "test", MaxReadBytes: tc.asked})
			if err != nil {
				t.Fatalf("connect: %v\nstderr: %s", err, stderr.String())
			}
			defer r.Close()

			var ids []string
			for _, s := range r.Sets() {
				ids = append(ids, s.ID)
			}
			if got := strings.Join(ids, " "); got != "workspace-mcp/standard dax/stray" {
				t.Errorf("sets %q", got)
			}
			list, err := r.Tools(ctx)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(list)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), tc.want) {
				t.Errorf("no tool says %q: %s", tc.want, raw)
			}
			res, err := r.Call(ctx, connect.Call{Tool: "shout", Call: agenttool.Call{ID: "s", Args: json.RawMessage(`{}`)}})
			if err != nil || res.Output.String() != "shouted" {
				t.Errorf("shout = %q, %v", res.Output.String(), err)
			}
			p, err := r.Start(ctx, workspace.Command{Args: []string{"sh", "-c", "echo $$; exec sleep 1000"}})
			if err != nil {
				t.Fatal(err)
			}
			out := bufio.NewReader(p.Stdout())
			line, err := out.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			pid := strings.TrimSpace(line)
			go io.Copy(io.Discard, out)

			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			select {
			case err := <-exited:
				if err != nil {
					t.Errorf("exited: %v\nstderr: %s", err, stderr.String())
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("did not exit at the signal\nstderr: %s", stderr.String())
			}
			if exec.Command("kill", "-0", pid).Run() == nil {
				exec.Command("kill", pid).Run()
				t.Errorf("process %s outlived the server", pid)
			}
			sc := bufio.NewScanner(strings.NewReader(seen.String()))
			sc.Buffer(nil, 1<<20)
			for sc.Scan() {
				var msg struct {
					JSONRPC string `json:"jsonrpc"`
				}
				if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
					t.Errorf("standard output carried %q", sc.Text())
				}
			}
			if !strings.Contains(stderr.String(), "stray output") {
				t.Errorf("the stray print is not on standard error: %q", stderr.String())
			}
		})
	}
}
