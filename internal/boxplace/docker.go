package boxplace

// This file is what a box does with docker on this machine, apart from the
// place maker's own: the images a box's units run, made ready.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// Runner runs docker with args and returns what it wrote on standard
// output; its error carries what it wrote on standard error.
type Runner interface {
	Docker(ctx context.Context, args ...string) ([]byte, error)
}

// Call is a docker command with more than arguments: variables for
// docker's own environment, beside this process's, which its arguments
// name without their values (a unit's secrets, `-e NAME`), and its
// standard input (a Dockerfile).
type Call struct {
	Args  []string
	Env   []string
	Stdin []byte
}

// CallRunner is a Runner that also runs a Call. CLI is one; a unit with
// secrets or a build needs one.
type CallRunner interface {
	Runner
	DockerCall(ctx context.Context, c Call) ([]byte, error)
}

// CLI is the docker command on PATH.
type CLI struct{}

// Docker runs docker.
func (c CLI) Docker(ctx context.Context, args ...string) ([]byte, error) {
	return c.DockerCall(ctx, Call{Args: args})
}

// DockerCall runs docker with c's environment and input. What docker
// says on standard error is the error's, and never a value from Env:
// docker does not print a variable `-e NAME` takes from its own.
func (CLI) DockerCall(ctx context.Context, c Call) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", c.Args...)
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("docker %s: %s", c.Args[0], tail(msg, 2000))
		}
		return out, fmt.Errorf("docker %s: %w", c.Args[0], err)
	}
	return out, nil
}

// tail is the last n bytes of s, a build's last lines.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Images makes the images a box runs ready through a Runner.
type Images struct {
	Runner Runner
	// Starting, when set, is told before a pull or a build.
	Starting func(msg string)
}

// PrepareImage makes image ready to run: with build set, it is built from
// build unless docker has it; otherwise it is pulled unless docker has it.
// The tag of a build is a hash of its declaration, so an image docker has is
// that declaration's. Starting is told before a pull or a build.
func (i *Images) PrepareImage(ctx context.Context, image string, build *boxconfig.Build) error {
	if _, err := i.Runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", image); err == nil {
		return nil
	}
	if build != nil {
		if i.Starting != nil {
			i.Starting(fmt.Sprintf("building %s from %s; it is built once", image, build.Base))
		}
		if _, err := i.call(ctx, Call{Args: []string{"build", "-t", image, "-"}, Stdin: []byte(build.Dockerfile())}); err != nil {
			return fmt.Errorf("build %s: %w", image, err)
		}
		return nil
	}
	if i.Starting != nil {
		i.Starting(fmt.Sprintf("pulling %s", image))
	}
	if _, err := i.call(ctx, Call{Args: []string{"pull", image}}); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	return nil
}

// call runs a Call through the Runner, which must be a CallRunner.
func (i *Images) call(ctx context.Context, call Call) ([]byte, error) {
	cr, ok := i.Runner.(CallRunner)
	if !ok {
		return nil, fmt.Errorf("docker %s: this runner gives docker no environment or input", call.Args[0])
	}
	return cr.DockerCall(ctx, call)
}
