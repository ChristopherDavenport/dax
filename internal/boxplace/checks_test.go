package boxplace

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

func goTestCheck() boxconfig.Check {
	return boxconfig.Check{
		Description:  "the project's tests",
		Plan:         boxconfig.Plan{Run: []boxconfig.PlanCommand{{Argv: []string{"go", "test", "./..."}, Dir: "sub", Env: map[string]string{"CGO_ENABLED": "0"}}}, Restore: []string{"**/*_test.go"}, TimeoutSeconds: 60},
		RefuseWrites: true,
	}
}

// The checks of a resolved box are the box server's, field for field.
func TestBoxChecksAreTheConfigsPlans(t *testing.T) {
	c := goTestCheck()
	c.Plan.Baseline = &boxconfig.Baseline{Build: []boxconfig.PlanCommand{{Argv: []string{"go", "mod", "download"}}}}
	c.Plan.Build = []boxconfig.PlanCommand{{Argv: []string{"go", "build", "./..."}}}
	c.Plan.Remove = []string{"**/vendor/**"}
	got := boxChecks(map[string]boxconfig.Check{"test": c})["test"]
	if got.Description != c.Description || !got.RefuseWrites {
		t.Errorf("check %+v", got)
	}
	p := got.Plan
	if p.Run[0].Argv[2] != "./..." || p.Run[0].Dir != "sub" || p.Run[0].Env["CGO_ENABLED"] != "0" || p.Build[0].Argv[1] != "build" ||
		p.Baseline == nil || p.Baseline.Build[0].Argv[2] != "download" || p.Restore[0] != "**/*_test.go" || p.Remove[0] != "**/vendor/**" || p.TimeoutSeconds != 60 {
		t.Errorf("plan %+v", p)
	}
	if boxChecks(nil) != nil {
		t.Error("no checks is nil")
	}
	// What this package converts passes the library's own checks.
	if err := box.CheckChecks(boxChecks(map[string]boxconfig.Check{"test": c})); err != nil {
		t.Errorf("the library refuses a check the config accepts: %v", err)
	}
}

// A box's language servers are the profile's list over the host's, resolved by
// the library (all is every shipped one).
func TestBoxLanguageServers(t *testing.T) {
	if c := configOf(t, boxconfig.HostConfig{LanguageServers: []string{"go"}, LanguageServersMax: 2}); strings.Join(c.LanguageServers, ",") != "go" || c.LanguageServersMax != 2 {
		t.Errorf("language servers %q, at most %d", c.LanguageServers, c.LanguageServersMax)
	}
	if c := configOf(t, boxconfig.HostConfig{LanguageServers: []string{"all"}}); len(c.LanguageServers) < 2 {
		t.Errorf("all = %q", c.LanguageServers)
	}
	if c := configOf(t, boxconfig.HostConfig{}); len(c.LanguageServers) != 0 {
		t.Errorf("no config = %q", c.LanguageServers)
	}
}

// The box derives checks from the project with no config, and none when they are off.
// In the box server's config nil is every ecosystem and an empty list none.
func TestEcosystemChecksReachTheBox(t *testing.T) {
	if got := configOf(t, boxconfig.HostConfig{}).EcosystemChecks; len(got) != 1 || got[0] != "all" {
		t.Errorf("default %q", got)
	}
	if got := configOf(t, boxconfig.HostConfig{EcosystemChecks: boxconfig.NewEcosystemChecks("off")}).EcosystemChecks; got == nil || len(got) != 0 {
		t.Errorf("off: %#v, want an empty list and not nil", got)
	}
}

// project_file and the services are the profile's over the host's.
func TestProjectFileAndServicesReachTheBox(t *testing.T) {
	for _, c := range []struct {
		name string
		host boxconfig.HostConfig
		want string
	}{
		{"default", boxconfig.HostConfig{}, "on"},
		{"host off", boxconfig.HostConfig{ProjectFile: "off"}, "off"},
		{"host off, profile on", boxconfig.HostConfig{ProjectFile: "off", DefaultProfile: "p", Units: map[string]boxconfig.Unit{"workspace": {}}, Profiles: map[string]boxconfig.Profile{"p": {Workspace: "workspace", ProjectFile: "on"}}}, "on"},
	} {
		if got := configOf(t, c.host).ProjectFile; got != c.want {
			t.Errorf("%s: ProjectFile %q, want %q", c.name, got, c.want)
		}
	}
	if s := configOf(t, boxconfig.HostConfig{}).Services; s != nil {
		t.Errorf("no services config: %+v", s)
	}
	c := configOf(t, boxconfig.HostConfig{
		Services: &boxconfig.Services{File: "compose.yaml", Images: []string{"busybox:latest"}, ReadySeconds: 20, Max: 3},
		Checks:   map[string]boxconfig.Check{"it": {Services: []string{"web"}, Plan: goTestCheck().Plan}},
	})
	if s := c.Services; s == nil || s.File != "compose.yaml" || len(s.Images) != 1 || s.ReadySeconds != 20 || s.Max != 3 {
		t.Errorf("Services = %+v", s)
	}
	if got := c.Checks["it"].Services; len(got) != 1 || got[0] != "web" {
		t.Errorf("the check's services = %q", got)
	}
}
