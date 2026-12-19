package boxconfig

import (
	"reflect"
	"strings"
	"testing"
)

func withServices(c Check, names ...string) Check { c.Services = names; return c }

// services is the host's and a profile's: the profile's replaces the host's whole.
func TestServicesInTheHostConfig(t *testing.T) {
	h := HostConfig{
		Services: &Services{File: "compose.yaml", Images: []string{"busybox:latest"}, Max: 3},
		Units:    map[string]Unit{"workspace": {}},
		Profiles: map[string]Profile{
			"default": {Workspace: "workspace"},
			"own":     {Workspace: "workspace", Services: &Services{File: "/etc/own.yaml"}},
		},
		DefaultProfile: "default",
	}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	for profile, want := range map[string]*Services{"default": h.Services, "own": {File: "/etc/own.yaml"}} {
		r, err := h.Resolve(Request{Profile: profile})
		if err != nil || !reflect.DeepEqual(r.Services, want) {
			t.Errorf("profile %s: %+v, %v; want %+v", profile, r.Services, err, want)
		}
	}
	r, _ := h.Resolve(Request{Profile: "default"})
	r.Services.Images[0] = "changed"
	if h.Services.Images[0] != "busybox:latest" {
		t.Error("the resolved services share the host's list")
	}
	none := HostConfig{Units: map[string]Unit{"workspace": {}}, Profiles: map[string]Profile{"default": {Workspace: "workspace"}}}
	if r, err := none.Resolve(Request{}); err != nil || r.Services != nil {
		t.Errorf("no services: %+v, %v", r.Services, err)
	}
}

func TestServicesAreValidated(t *testing.T) {
	prof := func(s *Services) HostConfig {
		return HostConfig{Units: map[string]Unit{"workspace": {}}, Profiles: map[string]Profile{"default": {Workspace: "workspace", Services: s}}}
	}
	for _, c := range []struct {
		name string
		h    HostConfig
		want string
	}{
		{"no file and no images", HostConfig{Services: &Services{}}, "services: give file"},
		{"nul", HostConfig{Services: &Services{File: "a\x00b"}}, "services.file"},
		{"empty image", HostConfig{Services: &Services{File: "c.yaml", Images: []string{""}}}, "services.images"},
		{"space image", HostConfig{Services: &Services{File: "c.yaml", Images: []string{"a b"}}}, "services.images"},
		{"ready", HostConfig{Services: &Services{File: "c.yaml", ReadySeconds: 301}}, "services.ready_seconds"},
		{"volume", HostConfig{Services: &Services{File: "c.yaml", VolumeBytes: -1}}, "services.volume_bytes"},
		{"max", HostConfig{Services: &Services{File: "c.yaml", Max: -1}}, "services.max"},
		{"profile", prof(&Services{}), "profiles.default.services: give file"},
	} {
		if err := c.h.Check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
}

// A check that names services needs a services member in what the session resolves.
func TestACheckWithServicesNeedsServices(t *testing.T) {
	units := map[string]Unit{"workspace": {}}
	for _, c := range []struct {
		name    string
		h       HostConfig
		profile string
		want    string // "" is accepted
	}{
		{"host check, no services", HostConfig{Units: units, Checks: map[string]Check{"db": withServices(goTest(), "web")}, Profiles: map[string]Profile{"default": {Workspace: "workspace"}}}, "", "check db"},
		{"host check, host services", HostConfig{Units: units, Services: &Services{File: "c.yaml"}, Checks: map[string]Check{"db": withServices(goTest(), "web")}, Profiles: map[string]Profile{"default": {Workspace: "workspace"}}}, "", ""},
		{"profile check, no services", HostConfig{Units: units, Profiles: map[string]Profile{"default": {Workspace: "workspace", Checks: map[string]Check{"it": withServices(goTest(), "web")}}}}, "", "check it (profile default)"},
		{"profile check, profile services", HostConfig{Units: units, Profiles: map[string]Profile{"default": {Workspace: "workspace", Services: &Services{File: "c.yaml"}, Checks: map[string]Check{"it": withServices(goTest(), "web")}}}}, "", ""},
		{"no profiles, host check", HostConfig{Checks: map[string]Check{"db": withServices(goTest(), "web")}}, "", "check db"},
	} {
		err := c.h.Check()
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			} else if r, err := c.h.Resolve(Request{}); err != nil || len(r.Checks) == 0 {
				t.Errorf("%s: resolve %+v, %v", c.name, r.Checks, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
}

func TestServicesJSON(t *testing.T) {
	h, err := decodeHostConfig("box-host.json", []byte(`{"services":{"file":"compose.yaml","images":["busybox:latest"],"ready_seconds":30},
"checks":{"it":{"services":["web"],"plan":{"run":[{"argv":["go","test"]}]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := h.Resolve(Request{})
	if err != nil || r.Services == nil || r.Services.ReadySeconds != 30 || !reflect.DeepEqual(r.Checks["it"].Services, []string{"web"}) {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := decodeHostConfig("box-host.json", []byte(`{"services":{"file":"c.yaml","pull":true}}`)); err == nil || !strings.Contains(err.Error(), "pull") {
		t.Errorf("an unknown field: %v", err)
	}
}

// images alone is a services member: the project's workspace.md names the file.
func TestServicesWithImagesAlone(t *testing.T) {
	h := HostConfig{Services: &Services{Images: []string{"postgres:*"}}, Units: map[string]Unit{"workspace": {}}, Profiles: map[string]Profile{"default": {Workspace: "workspace"}}}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
}

// project_file is the host's, the profile's replacing it, on when neither says.
func TestProjectFileInTheHostConfig(t *testing.T) {
	units := map[string]Unit{"workspace": {}}
	for _, c := range []struct {
		name          string
		host, profile string
		want, refused string
	}{
		{"neither", "", "", "on", ""},
		{"host off", "off", "", "off", ""},
		{"profile on over host off", "off", "on", "on", ""},
		{"profile off over host on", "on", "off", "off", ""},
		{"host junk", "maybe", "", "", `project_file "maybe"`},
		{"profile junk", "", "yes", "", `profiles.default.project_file "yes"`},
	} {
		h := HostConfig{ProjectFile: c.host, Units: units, Profiles: map[string]Profile{"default": {Workspace: "workspace", ProjectFile: c.profile}}}
		err := h.Check()
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: %v; want %q", c.name, err, c.refused)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		r, err := h.Resolve(Request{})
		if err != nil || r.ProjectFile != c.want {
			t.Errorf("%s: resolved %q, %v; want %q", c.name, r.ProjectFile, err, c.want)
		}
	}
	h, err := decodeHostConfig("box-host.json", []byte(`{"project_file":"off"}`))
	if err != nil || h.ProjectFile != "off" {
		t.Errorf("json: %+v, %v", h.ProjectFile, err)
	}
}
