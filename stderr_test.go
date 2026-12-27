package dax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// What dax warns of as a session opens is written to standard error under -p,
// in another process as the docker tests run it: they take a warning's absence
// there to mean it was not given.
func TestAWarningAtTheOpenIsOnStandardErrorUnderP(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	root := t.TempDir()
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	// A server the project names and no one has trusted is warned of.
	write(t, filepath.Join(project, ".dax", "config.json"), `{"mcp_servers":{"p":{"command":"not-run"}}}`)
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(&echo.Adapter{})))
	defer server.Close()
	cmd := exec.CommandContext(ctx, os.Args[0],
		"--provider", "openresponses", "--base-url", server.URL+"/v1", "--model", "m",
		"--sessions", filepath.Join(root, "sessions"), "-p", "do it")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), workspaceMCPEnv+"=1", "HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
	var stdout, stderr lockedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("dax -p: %v\n%s%s", err, stdout.String(), stderr.String())
	}
	const warning = "dax: not starting the MCP servers this project's config names (p)"
	if !strings.Contains(stderr.String(), warning) || strings.Contains(stdout.String(), warning) {
		t.Errorf("standard error %q, output %q; want %q on the first alone", stderr.String(), stdout.String(), warning)
	}
}
