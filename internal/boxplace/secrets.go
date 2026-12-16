package boxplace

// This file is a unit's secret reference, resolved on this machine.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// SecretResolver resolves secret references on this machine.
type SecretResolver struct {
	// LookupEnv resolves an env: secret; nil is os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// CommandEnv is the environment a command: secret's line runs with; nil is
	// this process's. CommandDir is the directory it runs in; empty is this
	// process's.
	CommandEnv []string
	CommandDir string
}

// Resolve is the value of the secret reference ref: env: from LookupEnv,
// command: run with sh, its output trimmed, file: read and trimmed of its
// last newline. An error holds no value.
func (s SecretResolver) Resolve(ctx context.Context, ref string) (string, error) {
	kind, rest, _ := strings.Cut(ref, ":")
	switch kind {
	case "env":
		lookup := s.LookupEnv
		if lookup == nil {
			lookup = os.LookupEnv
		}
		v, ok := lookup(rest)
		if !ok || v == "" {
			return "", errors.New("not set where the box host runs; for a local box host name it in executor.pass_env")
		}
		return v, nil
	case "command":
		// A shell is found on this process's PATH, which may name a directory
		// a box writes: a caller that gives the line its own environment gets
		// the system's.
		shell := "sh"
		if s.CommandEnv != nil {
			shell = "/bin/sh"
		}
		cmd := exec.CommandContext(ctx, shell, "-c", rest)
		cmd.Env, cmd.Dir = s.CommandEnv, s.CommandDir
		// What the line leaves running, holding its output, is not waited for.
		cmd.WaitDelay = 10 * time.Second
		out, err := cmd.Output()
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
		if err != nil {
			// Its standard error may hold what it was resolving: only the
			// status is said.
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return "", fmt.Errorf("the command failed (exit %d)", ee.ExitCode())
			}
			return "", errors.New("the command could not run")
		}
		v := strings.TrimSpace(string(out))
		if v == "" {
			return "", errors.New("the command gave nothing")
		}
		return v, nil
	case "file":
		b, err := os.ReadFile(rest)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", errors.New("no such file")
			}
			return "", errors.New("the file cannot be read")
		}
		v := strings.TrimRight(string(b), "\r\n")
		if v == "" {
			return "", errors.New("the file is empty")
		}
		return v, nil
	}
	return "", errors.New("not a reference")
}
