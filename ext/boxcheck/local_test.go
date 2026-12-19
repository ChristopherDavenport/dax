package boxcheck

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/check"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// A check the user's file names replaces a derived one of the same name, and the derived
// ones the file does not name are there beside it.
func TestAConfiguredCheckReplacesADerivedOne(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/m\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	derived, _, err := check.DiscoverEcosystem(context.Background(), os.DirFS(dir), check.EcosystemOptions{Enabled: []string{"all"}})
	if err != nil || len(derived) < 2 {
		t.Fatalf("derived %v, %v", derived, err)
	}
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	l := &Local{
		Checks:   map[string]check.Check{"go-test": {Description: "my own go test", Plan: workspace.Plan{Run: []workspace.PlanCommand{{Argv: []string{"true"}}}}}},
		KeptRuns: 8, StateDir: t.TempDir(), Derived: derived,
	}
	tools := l.tools(extension.ToolEnv{Workspace: ws, Files: tool.NewFiles(ws)})
	var status agenttool.Tool
	for _, tl := range tools {
		if tl.Name() == "check_status" {
			status = tl
		}
	}
	if status == nil {
		t.Fatalf("no check_status in %d tools", len(tools))
	}
	res, err := status.Execute(context.Background(), agenttool.Call{ID: "c", Args: json.RawMessage(`{}`)})
	out := res.Output.Text
	if err != nil || !strings.Contains(out, "my own go test") || !strings.Contains(out, "go-vet") {
		t.Errorf("status %q, %v", out, err)
	}
}
