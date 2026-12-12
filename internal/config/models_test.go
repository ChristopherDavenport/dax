package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/provider"
)

// catalogue is a user's config with three entries: two on one
// openresponses connection and one on anthropic.
const catalogue = `{
  "models": {
    "big": {"provider": "openresponses", "model": "org/big", "use": "hard work", "base_url": "https://r.example/v1", "api_key_env": "R_KEY", "effort": "high"},
    "small": {"provider": "openresponses", "model": "org/small", "use": "quick looks", "base_url": "https://r.example/v1", "api_key_env": "R_KEY"},
    "claude": {"provider": "anthropic", "model": "claude-x", "use": "reviews"}
  },
  "model": "big",
  "subagent_default": "small"
}`

func TestAModelCatalogueResolves(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		flags                        Flags
		model, effort, subagent, ent string
	}{
		{name: "files", model: "org/big", effort: "high", subagent: "small", ent: "big"},
		{name: "effort flag", flags: Flags{Effort: ptr("low")}, model: "org/big", effort: "low", subagent: "small", ent: "big"},
		{name: "model flag", flags: Flags{Model: ptr("small")}, model: "org/small", effort: "low", subagent: "small", ent: "small"},
		{name: "subagent flag", flags: Flags{SubagentModel: ptr("claude")}, model: "org/big", effort: "high", subagent: "claude", ent: "big"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve([]Layer{parse(t, catalogue, false)}, tc.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.Provider != "openresponses" && tc.ent != "claude" || s.Model != tc.model || s.MainEntry != tc.ent {
				t.Errorf("main = %s %s (entry %s), want openresponses %s (entry %s)", s.Provider, s.Model, s.MainEntry, tc.model, tc.ent)
			}
			if s.BaseURL != "https://r.example/v1" || s.APIKeyEnv != "R_KEY" {
				t.Errorf("connection = %s %s, want the main entry's", s.BaseURL, s.APIKeyEnv)
			}
			if s.Effort != tc.effort {
				t.Errorf("effort = %s, want %s", s.Effort, tc.effort)
			}
			if s.SubagentDefault != tc.subagent || s.SubagentModel != "" {
				t.Errorf("subagent_default = %q (subagent_model %q), want %q", s.SubagentDefault, s.SubagentModel, tc.subagent)
			}
			if got := s.EntryNames(); !slices.Equal(got, []string{"big", "claude", "small"}) {
				t.Errorf("entries = %v", got)
			}
		})
	}
}

func TestAModelCatalogueRefuses(t *testing.T) {
	entry := func(name, body string) string {
		return `{"models": {"` + name + `": ` + body + `}, "model": "` + name + `"}`
	}
	ok := `{"provider": "anthropic", "model": "claude-x", "use": "reviews"}`
	for _, tc := range []struct {
		name, json string
		project    bool
		want       string
	}{
		{"missing use", entry("a", `{"provider": "anthropic", "model": "claude-x"}`), false, "models.a.use is required"},
		{"bad name", entry("1a", ok), false, `"1a" is not a name`},
		{"main", entry("main", ok), false, "models.main: main was a role"},
		{"subagent", entry("subagent", ok), false, "models.subagent: subagent was a role"},
		{"unknown provider", entry("a", `{"provider": "nope", "model": "m", "use": "u"}`), false, `models.a.provider "nope"`},
		{"same id on two connections", `{"models": {
			"a": {"provider": "openresponses", "model": "m", "use": "u", "base_url": "https://a.example/v1"},
			"b": {"provider": "openresponses", "model": "m", "use": "u", "base_url": "https://b.example/v1"}}, "model": "a"}`, false, "both name model m on two connections"},
		{"model not an entry", `{"models": {"a": ` + ok + `}, "model": "claude-x"}`, false, `model "claude-x"`},
		{"subagent_default not an entry", `{"models": {"a": ` + ok + `}, "model": "a", "subagent_default": "b"}`, false, `subagent_default "b": not an entry`},
		{"subagent_default without models", `{"subagent_default": "b"}`, false, "has no models"},
		{"top-level provider", `{"models": {"a": ` + ok + `}, "model": "a", "provider": "anthropic"}`, false, "provider (/home/u/.config/dax/config.json): beside models"},
		{"top-level base_url", `{"models": {"a": ` + ok + `}, "model": "a", "base_url": "https://x.example/v1"}`, false, "base_url (/home/u/.config/dax/config.json): beside models"},
		{"plan_model on another connection", `{"models": {"a": ` + ok + `, "b": {"provider": "openrouter", "model": "o/m", "use": "u"}}, "model": "a", "plan_model": "b"}`, false, `plan_model "b": the entry is on another connection`},
		{"plan_model not an entry", `{"models": {"a": ` + ok + `}, "model": "a", "plan_model": "claude-x"}`, false, `plan_model "claude-x": not an entry`},
		{"entry connection field", entry("a", `{"provider": "anthropic", "model": "claude-x", "use": "u", "api_key_env": "K"}`), false, "models.a.api_key_env is for the openresponses provider"},
		{"models in a project", `{"models": {"a": ` + ok + `}}`, true, "models: a project file may only tighten"},
		{"subagent_default in a project", `{"subagent_default": "a"}`, true, "subagent_default: a project file may only tighten"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/home/u/.config/dax/config.json"
			if tc.project {
				path = "/work/proj/.dax/config.json"
			}
			l, err := Parse([]byte(tc.json), path, tc.project)
			if err == nil {
				_, err = Resolve([]Layer{l}, Flags{}, "")
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one saying %q", err, tc.want)
			}
		})
	}
}

// subagent_model is refused beside models in one file, and across two.
func TestSubagentModelIsRefusedBesideModels(t *testing.T) {
	if _, err := Parse([]byte(catalogue[:len(catalogue)-1]+`, "subagent_model": "x"}`), "/home/u/.config/dax/config.json", false); err == nil || !strings.Contains(err.Error(), "subagent_default") {
		t.Errorf("one file: err = %v, want refused", err)
	}
	other := Layer{Path: "/home/u/.dax/config.json"}
	other.SubagentModel = "x"
	if _, err := Resolve([]Layer{other, parse(t, catalogue, false)}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), "subagent_model (/home/u/.dax/config.json)") {
		t.Errorf("two files: err = %v, want refused", err)
	}
}

// A later user file's entry replaces an earlier one of the same name;
// the other entries stay, and each says which file gave it.
func TestALaterFilesEntryReplacesAnEarlierOne(t *testing.T) {
	first := parse(t, catalogue, false)
	second, err := Parse([]byte(`{"models": {"small": {"provider": "anthropic", "model": "claude-s", "use": "cheap"}}}`), "/home/u/.dax/config.json", false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Resolve([]Layer{first, second}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	small, _ := s.Entry("small")
	if small.Provider != "anthropic" || small.Model != "claude-s" || small.Source != "/home/u/.dax/config.json" {
		t.Errorf("small = %+v, want the later file's", small)
	}
	if big, _ := s.Entry("big"); big.Model != "org/big" || big.Source != first.Path {
		t.Errorf("big = %+v, want the first file's", big)
	}
}

// Every entry's key variable is a credential no other child gets.
func TestCredentialsHoldEveryEntrysKey(t *testing.T) {
	l := parse(t, catalogue, false)
	s, err := Resolve([]Layer{l}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := provider.KeyEnv("anthropic")
	if want == "" {
		t.Fatal("anthropic has no key variable")
	}
	for name, got := range map[string][]string{"settings": s.Credentials(), "layer": l.Credentials()} {
		if !slices.Contains(got, "R_KEY") || !slices.Contains(got, want) {
			t.Errorf("%s credentials = %v, want R_KEY and %s", name, got, want)
		}
	}
	// A pass list may not hand an entry's key to the executor.
	if _, err := Parse([]byte(catalogue[:len(catalogue)-1]+`, "executor": {"pass_env": ["R_KEY"]}}`), l.Path, false); err == nil || !strings.Contains(err.Error(), "model's key") {
		t.Errorf("pass_env R_KEY: err = %v, want refused", err)
	}
}
