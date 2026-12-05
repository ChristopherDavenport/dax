// Package provider turns the provider setting into a model: the
// openresponses.Streamer the agent loop calls. A provider is a vendor,
// not a protocol: Ollama, OpenAI, OpenRouter and any other server that
// speaks Open Responses (the openresponses provider) all go through the
// openresponses client, each with its own defaults; Anthropic and
// Gemini go through their adapter modules, and so does vertex, which is
// Claude and Gemini on Google Vertex AI through those same two adapters.
// Keys come from the environment, or from a command the user names
// whose output is the key, and no error or log here carries one; vertex
// takes no key but Google's Application Default Credentials.
package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cloud.google.com/go/auth/oauth2adapt"
	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/vertex"
	"golang.org/x/oauth2/google"
	"google.golang.org/genai"

	"github.com/ChristopherDavenport/dax/internal/modelinfo"
	"github.com/ChristopherDavenport/dax/internal/provider/claudecode"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/providers/gemini"
)

// Defaults for each provider, used when neither a file nor a flag says
// otherwise.
const (
	OllamaURL     = "http://localhost:11434/v1"
	OpenAIURL     = "https://api.openai.com/v1"
	OpenRouterURL = "https://openrouter.ai/api/v1"
)

// The vertex provider's project and location come from Google Cloud's
// own variables, the ones its SDKs and genai read, not from any vendor's:
// the project from GOOGLE_CLOUD_PROJECT, else the credentials' own
// project, and the location from GOOGLE_CLOUD_LOCATION, else
// GOOGLE_CLOUD_REGION.
const (
	ProjectEnv  = "GOOGLE_CLOUD_PROJECT"
	LocationEnv = "GOOGLE_CLOUD_LOCATION"
	RegionEnv   = "GOOGLE_CLOUD_REGION"
)

// cloudPlatform is the OAuth scope Vertex AI takes.
const cloudPlatform = "https://www.googleapis.com/auth/cloud-platform"

// DefaultModel is the model each provider runs when none is named.
// The openresponses provider has none: the server decides what exists.
func DefaultModel(provider string) string {
	switch provider {
	case "openai":
		return "gpt-5"
	case "openrouter":
		return "deepseek/deepseek-v4-pro-0813"
	case "openresponses":
		return ""
	case "anthropic", "vertex":
		return "claude-sonnet-5-5"
	case "gemini":
		return "gemini-2.5-pro"
	case "claudecode":
		// The CLI's own alias, so the model is whatever the user's
		// Claude Code calls sonnet.
		return "sonnet"
	}
	return "qwen3.5:9b"
}

// DefaultSubagentModel is the model a provider's sub-agents run when
// none is named; empty means the main model.
func DefaultSubagentModel(provider string) string {
	if provider == "openrouter" {
		return "deepseek/deepseek-v4.1-flash"
	}
	return ""
}

// KeyEnv is the environment variable that holds the provider's API
// key, empty for a provider that takes none. The openresponses
// provider's is whatever Spec.KeyEnv names.
func KeyEnv(provider string) string {
	switch provider {
	case "openai":
		return "OPENAI_API_KEY"
	case "openrouter":
		return "OPENROUTER_API_KEY"
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "gemini":
		return "GEMINI_API_KEY"
	}
	return ""
}

// ErrNoKey is the error for a provider whose key variable is empty.
var ErrNoKey = errors.New("no API key")

// Spec says which model to build.
type Spec struct {
	Provider string
	// Model is the model name; empty takes DefaultModel.
	Model string
	// SubagentModel is the sub-agents' model name; empty takes
	// DefaultSubagentModel, and failing that the main model.
	SubagentModel string
	// BaseURL is for ollama, where empty takes the default; for
	// openresponses, where it is required; and for anthropic, where
	// empty is Anthropic's own API and otherwise a server that speaks
	// the Messages API.
	BaseURL string
	// KeyEnv names the variable holding the openresponses provider's
	// key; empty sends none. The other providers' are fixed.
	KeyEnv string
	// KeyCommand is a program and its arguments whose standard output
	// is the key, in place of the environment variable. It is run when
	// the model is built, again once the key is KeyTTL old, and again
	// when the server answers 401, so a key that expires is replaced
	// without a restart. It is for the providers that take a key.
	KeyCommand []string
	// KeyLogin says how to sign in again, a URL or a command, for the
	// error when KeyCommand fails or its key is refused; empty leaves
	// the error a general word about signing in.
	KeyLogin string
	// KeyScrub names the variables KeyCommand's environment loses: the
	// session's other credentials (each MCP server's token_env and
	// secret_env, each peer's token), which are theirs alone.
	KeyScrub []string
	// SessionHeader names the header each request carries the ID of
	// its run's session in, for a server that groups calls or keys a
	// prompt cache by session; empty sends none. A sub-agent's
	// requests carry the sub-agent's session.
	SessionHeader string
	// ClientHeader names the header each request carries Client in,
	// for a server that records which client called; empty sends none.
	ClientHeader string
	// Client is what ClientHeader carries, such as "dax/v0.0.5".
	Client string
	// CacheTTL is how long Claude's prompt cache keeps the main
	// conversation's prefix, "5m" or "1h"; empty is Claude's default,
	// five minutes. SubagentCacheTTL is the sub-agents'. Both are for
	// the anthropic and vertex providers.
	CacheTTL, SubagentCacheTTL string
	// Getenv reads the environment; nil is os.Getenv.
	Getenv func(string) string
	// Credentials finds the vertex provider's Google credentials; nil
	// is Application Default Credentials, which reads
	// GOOGLE_APPLICATION_CREDENTIALS or the file that
	// `gcloud auth application-default login` writes.
	Credentials func(context.Context) (*google.Credentials, error)
}

// Model is a provider's streamer and the model name it will be asked
// for.
type Model struct {
	Streamer openresponses.Streamer
	// SubagentStreamer is the streamer the sub-agents' requests go
	// through when the sub-agents' prompt cache lives for another time
	// than the main conversation's; nil, the usual case, is Streamer.
	SubagentStreamer openresponses.Streamer
	Name             string
	// SubagentName is the model the sub-agents are asked for.
	SubagentName string
	// Endpoint says where requests go, for the banner; it holds no key.
	Endpoint string
	// KeyEnv is the variable the key was read from, empty for none, so
	// that the child processes' environment can be kept free of it.
	KeyEnv string
	// Describer asks the vendor what a model supports; nil for a vendor
	// that publishes nothing (OpenAI, an openresponses server).
	Describer modelinfo.Describer
	// Close stops what the model runs beside the session, the
	// claudecode provider's CLI processes; nil for a model that runs
	// nothing.
	Close func() error
	// KeyStderr sends the key command's standard error to w as it runs,
	// os.Stderr until it is called; nil keeps it only for the error, for
	// a front that owns the screen. It is nil without a key command.
	KeyStderr func(w io.Writer)
}

// New builds the model for spec. No request is made.
func New(ctx context.Context, spec Spec) (Model, error) {
	getenv := spec.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	m := Model{Name: spec.Model, SubagentName: spec.SubagentModel}
	if m.Name == "" {
		m.Name = DefaultModel(spec.Provider)
	}
	if m.SubagentName == "" {
		m.SubagentName = DefaultSubagentModel(spec.Provider)
	}
	if m.SubagentName == "" {
		m.SubagentName = m.Name
	}
	// Settings errors come before a missing key, so a key is never
	// asked for on behalf of a setting that cannot work.
	switch spec.Provider {
	case "openresponses":
		if spec.BaseURL == "" {
			return m, errors.New("openresponses: base_url is required")
		}
		if m.Name == "" {
			return m, errors.New("openresponses: model is required")
		}
		m.KeyEnv = spec.KeyEnv
	case "ollama", "openai", "openrouter", "anthropic", "gemini", "vertex":
		if spec.KeyEnv != "" {
			return m, fmt.Errorf("%s: api_key_env is for the openresponses provider", spec.Provider)
		}
		if spec.BaseURL != "" && spec.Provider != "ollama" && spec.Provider != "anthropic" {
			return m, fmt.Errorf("%s: base_url is not supported; use the openresponses provider for another server", spec.Provider)
		}
		if spec.Provider == "anthropic" && spec.BaseURL != "" {
			if err := CheckMessagesBaseURL(spec.BaseURL); err != nil {
				return m, err
			}
		}
		m.KeyEnv = KeyEnv(spec.Provider)
		if spec.Provider == "vertex" {
			if spec.SessionHeader != "" || spec.ClientHeader != "" {
				return m, errors.New("vertex: session_header and client_header are not supported; Google's clients send their own")
			}
			if vertexLocation(getenv) == "" {
				return m, fmt.Errorf("vertex: set %s (or %s) in the environment", LocationEnv, RegionEnv)
			}
			for _, name := range []string{m.Name, m.SubagentName} {
				if vertexFamily(name) == "" {
					return m, errVertexModel(name)
				}
			}
		}
	case "claudecode":
		// The user's own Claude Code as the model. It takes no
		// key and no URL: the CLI is on whatever login it has.
		if spec.KeyEnv != "" || len(spec.KeyCommand) > 0 || spec.KeyLogin != "" {
			return m, errors.New("claudecode: it takes no key; the claude CLI uses its own login")
		}
		if spec.BaseURL != "" || spec.SessionHeader != "" || spec.ClientHeader != "" {
			return m, errors.New("claudecode: base_url, session_header and client_header are not supported; the claude CLI makes the requests")
		}
	default:
		return m, fmt.Errorf("unknown provider %q", spec.Provider)
	}
	for _, t := range []struct{ field, ttl string }{{"cache_ttl", spec.CacheTTL}, {"subagent_cache_ttl", spec.SubagentCacheTTL}} {
		if t.ttl == "" {
			continue
		}
		if _, ok := cacheTTLs[t.ttl]; !ok {
			return m, fmt.Errorf("%s %q: want 5m or 1h", t.field, t.ttl)
		}
		if spec.Provider != "anthropic" && spec.Provider != "vertex" {
			return m, fmt.Errorf("%s: %s is for Claude's prompt cache, on the anthropic or vertex provider", spec.Provider, t.field)
		}
	}
	var key string
	var keys *keySource
	// separate is whether the sub-agents have a streamer of their own
	// (claudeAdapters); otherwise they share Streamer.
	var separate bool
	switch {
	case len(spec.KeyCommand) > 0:
		switch spec.Provider {
		case "ollama", "vertex":
			return m, fmt.Errorf("%s: api_key_command is for a provider that takes a key", spec.Provider)
		}
		if spec.KeyEnv != "" {
			return m, fmt.Errorf("%s: api_key_command and api_key_env are two sources for one key; set one", spec.Provider)
		}
		// The key comes from the command, so there is no variable for
		// the children's environment to be kept free of.
		m.KeyEnv = ""
		keys = newKeySource(spec.KeyCommand, spec.KeyLogin, spec.KeyScrub)
		m.KeyStderr = keys.setEcho
		// Run it now, so a command that cannot print a key is an error
		// before any request, as a missing variable is.
		if _, err := keys.Key(ctx); err != nil {
			return m, fmt.Errorf("%s: %w", spec.Provider, err)
		}
	case spec.KeyLogin != "":
		return m, fmt.Errorf("%s: api_key_login is for api_key_command, which is not set", spec.Provider)
	case m.KeyEnv != "":
		if key = strings.TrimSpace(getenv(m.KeyEnv)); key == "" {
			return m, fmt.Errorf("%s: %w: set %s in the environment (dax does not read keys from its config files)", spec.Provider, ErrNoKey, m.KeyEnv)
		}
	}
	switch spec.Provider {
	case "ollama", "openai", "openrouter", "openresponses":
		base := spec.BaseURL
		if base == "" {
			base = map[string]string{"ollama": OllamaURL, "openai": OpenAIURL, "openrouter": OpenRouterURL}[spec.Provider]
		}
		var opts []openresponses.ClientOption
		if key != "" {
			opts = append(opts, openresponses.WithAPIKey(key))
		}
		if keys != nil || spec.SessionHeader != "" || spec.ClientHeader != "" {
			opts = append(opts, openresponses.WithMiddleware(func(next http.RoundTripper) http.RoundTripper {
				return transport(spec, keys, bearer, next)
			}))
		}
		// A provider's own API refuses an item under another
		// provider's slug, such as Claude's redacted thinking kept
		// from before /model moved the session, so the client leaves
		// every such item out (openresponses extensions.md section
		// 1.6). An openresponses server may be a proxy over one of
		// those adapters that needs its items back, so it gets them.
		var aopts []openresponses.AdapterOption
		if spec.Provider != "openresponses" {
			aopts = append(aopts, openresponses.WithProviderSlugs())
		}
		m.Streamer = openresponses.NewClient(base, opts...).AsAdapter(aopts...)
		m.Endpoint = base
		switch spec.Provider {
		case "ollama":
			m.Describer = modelinfo.Ollama(base, nil)
		case "openrouter":
			m.Describer = modelinfo.OpenRouter(base, nil)
		}
	case "anthropic":
		var ropts []option.RequestOption
		if spec.BaseURL != "" {
			ropts = append(ropts, option.WithBaseURL(spec.BaseURL))
		}
		client := anthropicClient(spec, key, keys, ropts...)
		var sub openresponses.Adapter
		m.Streamer, sub, separate = claudeAdapters(client.Messages, spec)
		m.SubagentStreamer = sub
		m.Endpoint = "api.anthropic.com"
		if spec.BaseURL != "" {
			m.Endpoint = spec.BaseURL
		}
		m.Describer = modelinfo.Anthropic(&client.Models)
	case "vertex":
		find := spec.Credentials
		if find == nil {
			find = func(ctx context.Context) (*google.Credentials, error) {
				return google.FindDefaultCredentials(ctx, cloudPlatform)
			}
		}
		creds, err := find(ctx)
		if err != nil {
			return m, fmt.Errorf("vertex: no Google credentials (run gcloud auth application-default login): %w", err)
		}
		project := strings.TrimSpace(getenv(ProjectEnv))
		if project == "" {
			project = creds.ProjectID
		}
		if project == "" {
			return m, fmt.Errorf("vertex: no Google Cloud project: set %s in the environment", ProjectEnv)
		}
		location := vertexLocation(getenv)
		claude := sdk.NewClient(vertex.WithCredentials(ctx, location, project, creds))
		gc, err := genai.NewClient(ctx, &genai.ClientConfig{
			Backend:     genai.BackendVertexAI,
			Project:     project,
			Location:    location,
			Credentials: oauth2adapt.AuthCredentialsFromOauth2Credentials(creds),
		})
		if err != nil {
			return m, fmt.Errorf("vertex: %w", err)
		}
		var main, sub openresponses.Adapter
		main, sub, separate = claudeAdapters(claude.Messages, spec)
		g := gemini.New(gc)
		m.Streamer = vertexModels{claude: main, gemini: g}
		m.SubagentStreamer = vertexModels{claude: sub, gemini: g}
		m.Endpoint = "vertex ai " + project + "/" + location
		m.Describer = vertexDescriber{}
	case "claudecode":
		home, err := os.UserHomeDir()
		if err != nil {
			return m, fmt.Errorf("claudecode: %w", err)
		}
		dir := filepath.Join(home, ".dax", "claudecode")
		cc, err := claudecode.New(claudecode.Options{Dir: dir, Scrub: spec.KeyScrub, Logf: fileLog(filepath.Join(dir, "claudecode.log"))})
		if err != nil {
			return m, err
		}
		m.Streamer = cc
		m.Close = cc.Close
		m.Describer = claudecodeDescriber{cc}
		m.Endpoint = "claude CLI (its own login)"
	case "gemini":
		client, err := genai.NewClient(ctx, geminiConfig(key, keys, transport(spec, keys, googAPIKey, nil)))
		if err != nil {
			return m, fmt.Errorf("gemini: %w", err)
		}
		m.Streamer = gemini.New(client)
		m.Endpoint = "generativelanguage.googleapis.com"
		m.Describer = modelinfo.Gemini(client.Models)
	}
	if keys != nil {
		m.Streamer = withKeyErrors(m.Streamer, keys)
		if separate {
			m.SubagentStreamer = withKeyErrors(m.SubagentStreamer, keys)
		}
	}
	if !separate {
		m.SubagentStreamer = nil
	}
	return m, nil
}

// CheckMessagesBaseURL refuses an anthropic base_url that ends in /v1:
// the SDK adds /v1/messages itself, so such a URL would be sent to
// /v1/v1/messages and come back as a 404 from the server.
func CheckMessagesBaseURL(base string) error {
	u, err := url.Parse(base)
	if err != nil {
		return fmt.Errorf("anthropic: base_url %q: %w", base, err)
	}
	if p := strings.TrimRight(u.Path, "/"); p == "/v1" || strings.HasSuffix(p, "/v1") {
		return fmt.Errorf("anthropic: base_url %q ends in /v1, but the client adds /v1/messages itself; leave the /v1 off", base)
	}
	return nil
}

// vertexLocation is the Vertex AI location the environment names, empty
// for none.
func vertexLocation(getenv func(string) string) string {
	if l := strings.TrimSpace(getenv(LocationEnv)); l != "" {
		return l
	}
	return strings.TrimSpace(getenv(RegionEnv))
}

// anthropicClient is the Anthropic client for spec, authenticated with
// key or the command's key, with opts after New's own (a test's base
// URL). Both keys go as Authorization: Bearer, which is how
// anthropic-sdk-go v2 sends the environment's key, at API version
// 2026-10-21: one header for both paths, and the only one a key command
// that prints an auth token rather than an API key would be accepted in.
func anthropicClient(spec Spec, key string, keys *keySource, opts ...option.RequestOption) sdk.Client {
	return sdk.NewClient(append(anthropicOptions(key, keys, transport(spec, keys, bearer, nil)), opts...)...)
}

// anthropicOptions authenticates the Anthropic client with key, or with
// the command's key when keys is set, and sends through rt when it is
// not nil. The command's path drops the SDK's environment defaults, so
// no ANTHROPIC_* variable adds a credential beside the command's.
func anthropicOptions(key string, keys *keySource, rt http.RoundTripper) []option.RequestOption {
	opts := []option.RequestOption{option.WithAPIKey(key)}
	if keys != nil {
		opts = []option.RequestOption{option.WithoutEnvironmentDefaults()}
	}
	if rt != nil {
		opts = append(opts, option.WithHTTPClient(&http.Client{Transport: rt}))
	}
	return opts
}

// geminiConfig is the Gemini API client's config for key, or for the
// command's key when keys is set, sending through rt when it is not
// nil. genai insists on a key for this backend and sends it on every
// request; the transport overwrites it with the command's, so the
// placeholder never leaves the process.
func geminiConfig(key string, keys *keySource, rt http.RoundTripper) *genai.ClientConfig {
	cc := &genai.ClientConfig{APIKey: key, Backend: genai.BackendGeminiAPI}
	if keys != nil {
		cc.APIKey = "from-api-key-command"
	}
	if rt != nil {
		cc.HTTPClient = &http.Client{Transport: rt}
	}
	return cc
}

// fileLog appends what the claudecode provider reports to a file: it
// has no other place to say that a CLI session was started, restarted
// or resumed, since the front owns the screen.
func fileLog(path string) func(string, ...any) {
	return func(format string, args ...any) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
	}
}

// claudecodeDescriber says what the claude CLI knows of a model: the
// context window it serves it at, which sizes dax's compaction now
// that the CLI's own is off, and the efforts it takes. The CLI is
// asked, by a process that makes no request of the model, once for a
// model and a CLI version. A CLI that cannot be asked (not installed,
// too old to answer) leaves the model at assumedWindow, the smallest
// window a current Claude model has, and says the window is assumed.
type claudecodeDescriber struct{ m *claudecode.Model }

const assumedWindow = 200_000

func (d claudecodeDescriber) Describe(ctx context.Context, model string) (modelinfo.Info, error) {
	info := modelinfo.Info{Model: model, Source: "claudecode", ContextWindow: assumedWindow, WindowFrom: "claudecode default", Reasons: modelinfo.Yes}
	got, err := d.m.Describe(ctx, model)
	if err != nil {
		if known, ok := d.m.Info(model); ok && known.ContextWindow > 0 {
			info.ContextWindow, info.MaxOutput, info.WindowFrom = known.ContextWindow, known.MaxOutputTokens, ""
		}
		return info, nil
	}
	info.ContextWindow, info.MaxOutput, info.WindowFrom = got.ContextWindow, got.MaxOutputTokens, ""
	if got.Listed {
		// The CLI's own list. A model whose thinking cannot be turned
		// off has no none, so "think off" is fitted to its lowest
		// effort and dax says so.
		info.Efforts = []openresponses.ReasoningEffort{}
		if got.ThinkingOff {
			info.Efforts = append(info.Efforts, openresponses.ReasoningEffortNone)
		}
		for _, e := range got.Efforts {
			switch e {
			case "low":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortLow)
			case "medium":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortMedium)
			case "high":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortHigh)
			case "xhigh":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortXHigh)
			}
		}
	}
	return info, nil
}
