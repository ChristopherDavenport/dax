package boxconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func goTest() Check {
	return Check{Description: "go test", Plan: Plan{Run: []PlanCommand{{Argv: []string{"go", "test", "./..."}}}}}
}

// A host config's checks, and a profile's, are read in the library's shape and
// refused when they are not well formed.
func TestChecksInTheHostConfig(t *testing.T) {
	long := strings.Repeat("a", MaxArgBytes+1)
	many := func(n int) map[string]Check {
		m := map[string]Check{}
		for i := 0; i < n; i++ {
			m["c"+strings.Repeat("x", i%20)+string(rune('a'+i/20))+string(rune('a'+i%20))] = goTest()
		}
		return m
	}
	with := func(c Check) HostConfig { return HostConfig{Checks: map[string]Check{"test": c}} }
	tests := []struct {
		name string
		h    HostConfig
		err  string
	}{
		{"a check", HostConfig{Checks: map[string]Check{"test": goTest()}}, ""},
		{"a profile's check", HostConfig{Profiles: map[string]Profile{"default": {Workspace: "workspace", Checks: map[string]Check{"test": goTest()}}}}, ""},
		{"bad name", HostConfig{Checks: map[string]Check{"Test": goTest()}}, "checks.Test"},
		{"name starts with a digit", HostConfig{Checks: map[string]Check{"1": goTest()}}, "checks.1"},
		{"too many", HostConfig{Checks: many(MaxChecks + 1)}, "at most 16"},
		{"no run", with(Check{}), "checks.test.plan.run"},
		{"a shell line is not argv", with(Check{Plan: Plan{Run: []PlanCommand{{}}}}), "run[0].argv"},
		{"empty program", with(Check{Plan: Plan{Run: []PlanCommand{{Argv: []string{""}}}}}), "run[0].argv"},
		{"a long word", with(Check{Plan: Plan{Run: []PlanCommand{{Argv: []string{"go", long}}}}}), "run[0].argv"},
		{"a dir out of the place", with(Check{Plan: Plan{Run: []PlanCommand{{Argv: []string{"go"}, Dir: "../x"}}}}), "run[0].dir"},
		{"an absolute dir", with(Check{Plan: Plan{Run: []PlanCommand{{Argv: []string{"go"}, Dir: "/x"}}}}), "run[0].dir"},
		{"an env name with =", with(Check{Plan: Plan{Run: []PlanCommand{{Argv: []string{"go"}, Env: map[string]string{"A=B": "c"}}}}}), "run[0].env"},
		{"a bad build command", with(Check{Plan: Plan{Build: []PlanCommand{{}}, Run: goTest().Plan.Run}}), "build[0].argv"},
		{"a bad baseline command", with(Check{Plan: Plan{Baseline: &Baseline{Build: []PlanCommand{{}}}, Run: goTest().Plan.Run}}), "baseline.build[0].argv"},
		{"a negative timeout", with(Check{Plan: Plan{Run: goTest().Plan.Run, TimeoutSeconds: -1}}), "timeout_seconds"},
		{"a huge output bound", with(Check{Plan: Plan{Run: goTest().Plan.Run, MaxOutputBytes: MaxPlanOutput + 1}}), "max_output_bytes"},
		{"refuse_writes with nothing restored", with(Check{RefuseWrites: true, Plan: goTest().Plan}), "refuse_writes"},
		{"refuse_writes with a restore", with(Check{RefuseWrites: true, Plan: Plan{Run: goTest().Plan.Run, Restore: []string{"**/*_test.go"}}}), ""},
		{"a description with a newline", with(Check{Description: "a\nb", Plan: goTest().Plan}), "description"},
		{"a long description", with(Check{Description: strings.Repeat("d", MaxCheckDescBytes+1), Plan: goTest().Plan}), "description"},
		{"negative kept runs", HostConfig{CheckKeptRuns: -1}, "check_kept_runs"},
		{"too many kept runs", HostConfig{CheckKeptRuns: MaxCheckKeptRuns + 1}, "check_kept_runs"},
		{"negative clip", HostConfig{CheckClipBytes: -1}, "check_clip_bytes"},
		{"settings", HostConfig{CheckKeptRuns: 4, CheckClipBytes: 2048}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.h.Check()
			switch {
			case tt.err == "" && err != nil:
				t.Errorf("Check = %v, want none", err)
			case tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)):
				t.Errorf("Check = %v, want it to name %q", err, tt.err)
			}
		})
	}
}

// The JSON a user writes is strict as the rest of the file is: a plan's field
// the library does not know is refused, and the documented shape decodes.
func TestChecksJSON(t *testing.T) {
	good := `{"checks":{"lint":{"description":"vet","plan":{"run":[{"argv":["go","vet","./..."]}]}}},
"check_kept_runs":4,"check_clip_bytes":2048,
"profiles":{"default":{"workspace":"workspace","checks":{"test":{"refuse_writes":true,"plan":{"build":[{"argv":["go","mod","download"]}],"run":[{"argv":["go","test","./..."],"dir":"sub","env":{"CGO_ENABLED":"0"}}],"restore":["**/*_test.go"],"timeout_seconds":600,"max_output_bytes":1048576}}}}}}`
	h, err := decodeHostConfig("box-host.json", []byte(good))
	if err != nil {
		t.Fatal(err)
	}
	r, err := h.Resolve(Request{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Checks) != 2 || r.Checks["test"].Plan.Run[0].Dir != "sub" || !r.Checks["test"].RefuseWrites || r.Checks["lint"].Description != "vet" {
		t.Errorf("resolved checks %+v", r.Checks)
	}
	if h.CheckKeptRuns != 4 || h.CheckClipBytes != 2048 {
		t.Errorf("settings %d %d", h.CheckKeptRuns, h.CheckClipBytes)
	}
	bad := `{"checks":{"t":{"plan":{"run":[{"argv":["go"]}],"shell":"go test"}}}}`
	if _, err := decodeHostConfig("box-host.json", []byte(bad)); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Errorf("an unknown plan field: %v", err)
	}
}

// A profile's check of a host check's name replaces it; the others of the host
// stay; a profile that has none has the host's; a profile of another name has
// the host's alone.
func TestAProfilesChecksOverrideTheHostsByName(t *testing.T) {
	hostTest, profTest := goTest(), goTest()
	hostTest.Description = "the host's"
	profTest.Description = "the profile's"
	h := HostConfig{
		Checks: map[string]Check{"test": hostTest, "lint": goTest()},
		Units:  map[string]Unit{"workspace": {}},
		Profiles: map[string]Profile{
			"default": {Workspace: "workspace", Checks: map[string]Check{"test": profTest, "extra": goTest()}},
			"plain":   {Workspace: "workspace"},
		},
		DefaultProfile: "default",
	}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	names := func(m map[string]Check) []string { return sortedNames(m) }
	for _, tc := range []struct {
		profile string
		want    []string
		test    string
	}{
		{"default", []string{"extra", "lint", "test"}, "the profile's"},
		{"plain", []string{"lint", "test"}, "the host's"},
	} {
		r, err := h.Resolve(Request{Profile: tc.profile})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(names(r.Checks), tc.want) || r.Checks["test"].Description != tc.test {
			t.Errorf("profile %s: %v, test %q; want %v, %q", tc.profile, names(r.Checks), r.Checks["test"].Description, tc.want, tc.test)
		}
	}
	// Resolving takes nothing from the host's own map.
	if h.Checks["test"].Description != "the host's" {
		t.Error("Resolve changed the host's checks")
	}
}

// The checks are in the box host config, a file outside the project, and a
// project's own file has no such field: a host config that lies in the project
// is refused with its checks and all, so a repository cannot write a plan.
func TestChecksInAHostConfigInsideTheProjectAreRefused(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "cfg")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "box-host.json")
	if err := os.WriteFile(path, []byte(`{"checks":{"test":{"plan":{"run":[{"argv":["go","test","./..."]}]}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := LoadHostConfig(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.CheckOutside(project); err == nil || !strings.Contains(err.Error(), "outside the project") {
		t.Errorf("CheckOutside = %v, want the project's config refused", err)
	}
	if err := h.CheckOutside(t.TempDir()); err != nil {
		t.Errorf("CheckOutside over another project: %v", err)
	}
}

// language_servers is in the host config and in a profile; the profile's list
// replaces the host's (with its cap), [] turns them off, and a name that is not
// an ecosystem's is refused.
func TestLanguageServersInTheHostConfig(t *testing.T) {
	h := HostConfig{
		LanguageServers: []string{"go"}, LanguageServersMax: 2,
		Units: map[string]Unit{"workspace": {}},
		Profiles: map[string]Profile{
			"default": {Workspace: "workspace"},
			"rust":    {Workspace: "workspace", LanguageServers: []string{"rust", "go"}, LanguageServersMax: 3},
			"none":    {Workspace: "workspace", LanguageServers: []string{}},
		},
		DefaultProfile: "default",
	}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		profile string
		want    string
		max     int
	}{{"default", "go", 2}, {"rust", "rust,go", 3}, {"none", "", 0}} {
		r, err := h.Resolve(Request{Profile: tc.profile})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r.LanguageServers, ","); got != tc.want || r.LanguageServersMax != tc.max {
			t.Errorf("profile %s: %q max %d, want %q max %d", tc.profile, got, r.LanguageServersMax, tc.want, tc.max)
		}
	}
	for _, tc := range []struct {
		name string
		h    HostConfig
		err  string
	}{
		{"all", HostConfig{LanguageServers: []string{"all"}}, ""},
		{"not a name", HostConfig{LanguageServers: []string{"Go; rm"}}, "language_servers"},
		{"a cap with no servers", HostConfig{LanguageServersMax: 2}, "language_servers_max"},
		{"a negative cap", HostConfig{LanguageServers: []string{"go"}, LanguageServersMax: -1}, "language_servers_max"},
		{"a profile's bad name", HostConfig{Profiles: map[string]Profile{"default": {Workspace: "workspace", LanguageServers: []string{"x y"}}}}, "profiles.default.language_servers"},
	} {
		err := tc.h.Check()
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}

// peers_max is the host's and a profile's: the profile's replaces the host's when
// it gives one, and it is bounded.
func TestPeersMaxInTheHostConfig(t *testing.T) {
	h := HostConfig{
		PeersMax: 3,
		Units:    map[string]Unit{"workspace": {}},
		Profiles: map[string]Profile{
			"default": {Workspace: "workspace"},
			"wide":    {Workspace: "workspace", PeersMax: 8},
		},
		DefaultProfile: "default",
	}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	for profile, want := range map[string]int{"default": 3, "wide": 8} {
		r, err := h.Resolve(Request{Profile: profile})
		if err != nil || r.PeersMax != want {
			t.Errorf("profile %s: %d, %v; want %d", profile, r.PeersMax, err, want)
		}
	}
	// Set by neither, it is the default.
	h.PeersMax = 0
	if r, err := h.Resolve(Request{}); err != nil || r.PeersMax != 8 || DefaultPeersMax != 8 {
		t.Errorf("unset: %d, %v; want 8", r.PeersMax, err)
	}
	for _, bad := range []HostConfig{{PeersMax: -1}, {PeersMax: MaxPeers + 1}, {Profiles: map[string]Profile{"default": {Workspace: "workspace", PeersMax: 99}}}} {
		if err := bad.Check(); err == nil || !strings.Contains(err.Error(), "peers_max") {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// ecosystem_checks is "all" by default, "off", or a list; a profile's replaces the
// host's when it gives one, even "off".
func TestEcosystemChecksInTheHostConfig(t *testing.T) {
	parse := func(s string) HostConfig {
		t.Helper()
		h, err := decodeHostConfig("box-host.json", []byte(s))
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return h
	}
	got := func(h HostConfig, profile string) string {
		r, err := h.Resolve(Request{Profile: profile})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(r.EcosystemChecks, ",")
	}
	if g := got(parse(`{}`), ""); g != "all" {
		t.Errorf("default %q, want all", g)
	}
	h := parse(`{"ecosystem_checks":["go","rust"],"profiles":{"default":{"workspace":"workspace"},"off":{"workspace":"workspace","ecosystem_checks":"off"},"all":{"workspace":"workspace","ecosystem_checks":"all"}},"default_profile":"default"}`)
	for p, want := range map[string]string{"default": "go,rust", "off": "", "all": "all"} {
		if g := got(h, p); g != want {
			t.Errorf("profile %s: %q, want %q", p, g, want)
		}
	}
	if g := got(parse(`{"ecosystem_checks":"off"}`), ""); g != "" {
		t.Errorf("off: %q", g)
	}
	for _, bad := range []string{`{"ecosystem_checks":["go","off"]}`, `{"ecosystem_checks":["Go;x"]}`, `{"ecosystem_checks":3}`} {
		if _, err := decodeHostConfig("x", []byte(bad)); err == nil || !strings.Contains(err.Error(), "ecosystem_checks") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
