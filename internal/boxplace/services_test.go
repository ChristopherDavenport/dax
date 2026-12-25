package boxplace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// A box's services reach the maker's options (the images it may run) and the box
// server's (the reader of the person's compose file, its caps), and a check's
// services reach the box's check.
func TestBoxServices(t *testing.T) {
	o := options(t)
	o.Host = boxconfig.HostConfig{
		Services: &boxconfig.Services{File: "compose.yaml", Images: []string{"busybox:latest"}, ReadySeconds: 20, Max: 3},
		Checks: map[string]boxconfig.Check{"it": {
			Services: []string{"web"},
			Plan:     boxconfig.Plan{Run: []boxconfig.PlanCommand{{Argv: []string{"go", "test"}}}},
		}},
	}
	opts, req, err := Plan(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opts.Services.Caps.Images, []string{"busybox:latest"}) || opts.Services.Caps.MaxServices != 3 || opts.Services.ReadyWithin.Seconds() != 20 {
		t.Errorf("Services options = %+v", opts.Services)
	}
	bo := serverOptions(fakeServerMaker{}, req, o, ServerSettings{Name: "dax", Version: "v1"})
	if bo.Services.Read == nil || !slices.Equal(bo.Services.Caps.Images, []string{"busybox:latest"}) {
		t.Errorf("box services = %+v", bo.Services)
	}
	if !slices.Equal(bo.Checks["it"].Services, []string{"web"}) {
		t.Errorf("the check's services = %v", bo.Checks["it"].Services)
	}

	none := options(t)
	opts, req, err = Plan(t.Context(), none)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Services.Caps.Images) != 0 || serverOptions(fakeServerMaker{}, req, none, ServerSettings{}).Services.Read != nil {
		t.Errorf("no services config offers services: %+v", opts.Services)
	}

	bad := options(t)
	bad.Host = boxconfig.HostConfig{Services: &boxconfig.Services{}}
	if _, _, err := Plan(t.Context(), bad); err == nil {
		t.Error("a services member with no file is refused")
	}
}

// The compose file inside the project is refused in rw mode with the reader's own
// sentence, which the box's make reports; the same file is read from HEAD in clone mode.
func TestServicesFileInsideTheProjectInRWMode(t *testing.T) {
	dir := t.TempDir()
	o := options(t)
	o.Location = dir
	o.Host = boxconfig.HostConfig{Services: &boxconfig.Services{File: "compose.yaml", Images: []string{"busybox:latest"}}}
	bo := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: dir}, o, ServerSettings{Name: "dax"})
	_, _, err := bo.Services.Read(context.Background(), agentworkspace.ModeRW)
	if err == nil || !strings.Contains(err.Error(), "mode rw") || !strings.Contains(err.Error(), "outside the directory") {
		t.Fatalf("rw: %v", err)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	compose := "services:\n  web:\n    image: busybox:latest\n    command: [\"sleep\", \"600\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	svcs, _, err := bo.Services.Read(context.Background(), agentworkspace.ModeClone)
	if err != nil || len(svcs) != 1 || svcs[0].Name != "web" {
		t.Errorf("clone: %+v, %v", svcs, err)
	}
}
