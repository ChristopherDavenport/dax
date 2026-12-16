package box

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// filled is unit name as the box host makes it, the defaults for its kind in.
func filled(t *testing.T, name string, u Unit) Settings {
	t.Helper()
	h := HostConfig{Units: map[string]Unit{name: u}, Profiles: map[string]Profile{"default": {Workspace: name}}}
	if name != DefaultUnit {
		h = HostConfig{Units: map[string]Unit{DefaultUnit: {}, name: u}, Profiles: map[string]Profile{"default": {Workspace: DefaultUnit, MCP: []string{name}}}}
	}
	r, err := h.Resolve(Request{})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Workspace
	if name != DefaultUnit {
		s = r.Units[0]
	}
	s.Profile = ""
	return s
}

// What the session is told, and records, names a secret and never
// holds its reference or value.
func TestBoxInfo(t *testing.T) {
	h := HostConfig{
		Units: map[string]Unit{
			"workspace": {},
			"gh":        {Image: "node:24", Command: []string{"gh"}, Allow: []string{"api.github.com"}, Secrets: map[string]string{"GITHUB_TOKEN": "env:GH_SECRET_SOURCE"}},
		},
		Profiles: map[string]Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
	}
	r, err := h.Resolve(Request{})
	if err != nil {
		t.Fatal(err)
	}
	info, err := InfoOf(r, Where{Dir: "/home/me/src/app", UID: 1000, GID: 1000})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(info)
	if strings.Contains(string(data), "GH_SECRET_SOURCE") {
		t.Fatalf("the envelope holds a secret's reference: %s", data)
	}
	// Each unit carries its place statement, its secret by name.
	if n := strings.Count(string(data), `"place":{`); n != 2 {
		t.Fatalf("the envelope carries %d place statements, want 2: %s", n, data)
	}
	if !strings.Contains(string(data), `"secrets":{"source":"made","names":["GITHUB_TOKEN"]}`) {
		t.Fatalf("the envelope's place does not name the secret: %s", data)
	}
	for i := range info.Units {
		if info.Units[i].Place == nil {
			t.Fatalf("unit %s has no place statement", info.Units[i].Name)
		}
		info.Units[i].Place = nil
	}
	want := BoxInfo{Profile: "default", Units: []Envelope{
		{Name: "workspace", Kind: KindWorkspace, Image: DefaultImage, Runtime: DefaultRuntime, Files: "project rw", Internet: InternetOff},
		{Name: "gh", Kind: KindMCP, Image: "node:24", Runtime: DefaultRuntime, Files: "none", Internet: InternetAllow, Allow: []string{"api.github.com"}, Secrets: []string{"GITHUB_TOKEN"}},
	}}
	if !reflect.DeepEqual(info, want) {
		t.Fatalf("BoxInfo = %+v, want %+v", info, want)
	}
}
