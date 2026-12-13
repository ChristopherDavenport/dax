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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// fetchProxyVars are the variables of the download container that name its
// egress sidecar, which a fetch's commands must see to reach the entry's
// hosts at all: the container has no other way out, and no DNS.
var fetchProxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "NODE_USE_ENV_PROXY"}

// RunFetchPlan runs p's commands in order, each in p.Dir with the environment
// the plan gives: PATH, HOME and the proxy variables (fetchProxyVars) from
// this process, then p.Env, where a later entry for a name wins over an
// earlier one. Nothing else is inherited. The
// commands' output goes to stdout and stderr. It stops at the first command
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
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for _, k := range fetchProxyVars {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	env = append(env, p.Env...)

	var res FetchRunResult
	for _, argv := range p.Commands {
		line := strings.Join(argv, " ")
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = p.Dir
		cmd.Env = env
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			if ctx.Err() != nil {
				return res, fmt.Errorf("fetch-run: %s: %w", line, ctx.Err())
			}
			res.Failed, res.Exit = line, 127
			return res, nil
		}
		err := cmd.Wait()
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
