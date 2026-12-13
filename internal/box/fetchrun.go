package box

// This file is what a fetch's download container runs: the commands of its
// plan, in order, in the scratch copy. The daemon writes the plan as JSON
// beside the scratch copy, and `dax box fetch-run` reads it. Nothing here
// copies a file or reads the repository; it runs the commands and says how
// they ended.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// FetchPlan is what a download container runs: written by the daemon as plan.json beside the scratch copy.
type FetchPlan struct {
	Dir      string     `json:"dir"`      // absolute path in the container where the commands run
	Env      []string   `json:"env"`      // "NAME=value", added to a minimal environment
	Commands [][]string `json:"commands"` // run in order
}

// FetchRunResult is how a fetch's commands ended: how many exited 0, and the
// command that failed first, if one did. A failed command is a result, not an
// error of RunFetchPlan.
type FetchRunResult struct {
	Ran    int    `json:"ran"`              // commands that exited 0
	Failed string `json:"failed,omitempty"` // the failing command, joined by spaces
	Exit   int    `json:"exit,omitempty"`
}

// fetchWaitDelay is how long a command's output may stay open after the
// command has exited. It is a variable so that a test can shorten it.
var fetchWaitDelay = 10 * time.Second

// RunFetchPlan runs p's commands in order, each in p.Dir with this process's
// environment and then p.Env, where a later entry for a name wins over an
// earlier one. This process is the download container's, whose environment
// is the image's and the one the daemon gave it (the sidecar's proxy), and
// holds nothing of the box host's: the commands need all of it, the image's
// toolchain settings (RUSTUP_HOME, where uv keeps its Pythons) as much as
// the proxy, which is the container's only way out. The commands' output goes to stdout and stderr. It stops at the first command
// that exits non-zero or cannot start, which is a failure in the result with
// exit status 127 for one that cannot start. An error means the plan could
// not run at all: no commands, an empty command, a Dir that is not an
// absolute directory, or a context that ended.
func RunFetchPlan(ctx context.Context, p FetchPlan, stdout, stderr io.Writer) (FetchRunResult, error) {
	if len(p.Commands) == 0 {
		return FetchRunResult{}, errors.New("fetch-run: the plan has no commands")
	}
	for i, argv := range p.Commands {
		if len(argv) == 0 {
			return FetchRunResult{}, fmt.Errorf("fetch-run: command %d is empty", i+1)
		}
	}
	if !filepath.IsAbs(p.Dir) {
		return FetchRunResult{}, fmt.Errorf("fetch-run: dir %q: want an absolute path", p.Dir)
	}
	if fi, err := os.Stat(p.Dir); err != nil || !fi.IsDir() {
		return FetchRunResult{}, fmt.Errorf("fetch-run: dir %q: want an existing directory", p.Dir)
	}
	// exec.Cmd takes the last value of a name that appears twice, which is
	// the later-entry-wins rule the plan states.
	env := append(os.Environ(), p.Env...)

	var res FetchRunResult
	for _, argv := range p.Commands {
		line := strings.Join(argv, " ")
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = p.Dir
		cmd.Env = env
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		// stdout and stderr are not files, so Wait also waits for every process
		// holding them: a command that leaves a background process behind would
		// hold the download until that process ends. The delay ends the wait for
		// the output once the command itself has exited.
		cmd.WaitDelay = fetchWaitDelay
		if err := cmd.Start(); err != nil {
			if ctx.Err() != nil {
				return res, fmt.Errorf("fetch-run: %s: %w", line, ctx.Err())
			}
			res.Failed, res.Exit = line, 127
			return res, nil
		}
		err := cmd.Wait()
		// A command that exited 0 and was cut off from its output is a success;
		// the process it left behind is not the plan's.
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
			err = nil
		}
		if err == nil {
			res.Ran++
			continue
		}
		if ctx.Err() != nil {
			return res, fmt.Errorf("fetch-run: %s: %w", line, ctx.Err())
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return res, fmt.Errorf("fetch-run: %s: %w", line, err)
		}
		res.Failed, res.Exit = line, exitErr.ExitCode()
		return res, nil
	}
	return res, nil
}

// RunFetchPlanWithOutput is RunFetchPlan with the commands' output kept in
// memory, the last fetchOutputLimit bytes of it, and written to the file
// output when they end. A command that fails writes it too, and a plan that
// cannot run writes an empty file. The file is made new, so a file a command
// left in its place (a link, say) is replaced, not followed.
func RunFetchPlanWithOutput(ctx context.Context, p FetchPlan, output string) (FetchRunResult, error) {
	tail := &fetchTail{limit: fetchOutputLimit}
	res, err := RunFetchPlan(ctx, p, tail, tail)
	if rerr := os.Remove(output); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		err = errors.Join(err, rerr)
		return res, err
	}
	f, oerr := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if oerr != nil {
		return res, errors.Join(err, oerr)
	}
	if _, werr := f.Write(tail.Bytes()); werr != nil {
		err = errors.Join(err, werr)
	}
	if cerr := f.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	return res, err
}

// fetchTail is a writer that keeps the last limit bytes written to it. Its
// buffer holds at most three times limit bytes at a time, however much is
// written.
type fetchTail struct {
	buf   []byte
	limit int
}

// Write keeps the last limit bytes of p, and of what it already kept.
func (t *fetchTail) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= t.limit {
		t.buf = append(t.buf[:0], p[len(p)-t.limit:]...)
		return n, nil
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.limit {
		keep := copy(t.buf, t.buf[len(t.buf)-t.limit:])
		t.buf = t.buf[:keep]
	}
	return n, nil
}

// Bytes is the last limit bytes written, or all of them when there are fewer.
func (t *fetchTail) Bytes() []byte {
	if len(t.buf) <= t.limit {
		return t.buf
	}
	return t.buf[len(t.buf)-t.limit:]
}
