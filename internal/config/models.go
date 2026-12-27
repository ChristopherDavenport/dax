package config

// The model catalogue (docs/plans/proposals/model-catalogue.md): models,
// named entries each with its provider, its connection and what it is
// for, and subagent_default, the entry a sub-agent or a created peer
// runs when its call names none. The top level's provider, model and
// connection fields are the one-entry shorthand: a config with no
// models keeps them, and subagent_model, as before.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/dax/internal/provider"
)

// ModelEntry is one entry of models: a model, the connection its
// requests go through, and what it is for.
type ModelEntry struct {
	// Provider is one of Providers, and Model the provider's model id;
	// both required.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Use says when to use the model, in a line the main agent reads in
	// the model argument of agent_create; required.
	Use string `json:"use"`
	// The connection, as the top level's fields of the same names say it
	// for the shorthand. A claude-cli entry takes none of them, so every
	// claude-cli entry is the one claude-cli connection.
	BaseURL       string   `json:"base_url,omitempty"`
	APIKeyEnv     string   `json:"api_key_env,omitempty"`
	APIKeyCommand []string `json:"api_key_command,omitempty"`
	APIKeyLogin   string   `json:"api_key_login,omitempty"`
	SessionHeader string   `json:"session_header,omitempty"`
	ClientHeader  string   `json:"client_header,omitempty"`
	// CacheTTL is how long Claude's prompt cache keeps the prefix of the
	// entry's requests, 5m or 1h: the main conversation's when the entry
	// is model's (empty is provider.DefaultCacheTTL), a side unit's
	// otherwise (empty is Claude's five minutes). The anthropic and
	// vertex providers only.
	CacheTTL string `json:"cache_ttl,omitempty"`
	// Effort and Think are the reasoning the entry's requests ask for;
	// empty and nil leave the session's (effort, think, /think).
	Effort string `json:"effort,omitempty"`
	Think  *bool  `json:"think,omitempty"`
	// ContextWindow is the window, in tokens, the model is served at,
	// for a server that cannot say; 0 asks the vendor, as context_window
	// does for a model by name.
	ContextWindow int64 `json:"context_window,omitempty"`
}

// connection is the entry's connection.
func (e ModelEntry) connection() Connection {
	return Connection{Provider: e.Provider, BaseURL: e.BaseURL, APIKeyEnv: e.APIKeyEnv, APIKeyCommand: e.APIKeyCommand,
		APIKeyLogin: e.APIKeyLogin, SessionHeader: e.SessionHeader, ClientHeader: e.ClientHeader, CacheTTL: e.CacheTTL}
}

// Connection is where a model's requests go and how they are signed:
// what the top level's provider and connection fields say for the
// shorthand, and what each entry of models says of its own. Two entries
// with one connection are served by one provider.
type Connection struct {
	Provider, BaseURL, APIKeyEnv string
	APIKeyCommand                []string
	APIKeyLogin                  string
	SessionHeader, ClientHeader  string
	CacheTTL                     string
	// SubagentCacheTTL is the top level's alone; an entry has none.
	SubagentCacheTTL string
}

// Same reports whether c and o are one connection.
func (c Connection) Same(o Connection) bool {
	return c.Provider == o.Provider && c.BaseURL == o.BaseURL && c.APIKeyEnv == o.APIKeyEnv &&
		slices.Equal(c.APIKeyCommand, o.APIKeyCommand) && c.APIKeyLogin == o.APIKeyLogin &&
		c.SessionHeader == o.SessionHeader && c.ClientHeader == o.ClientHeader &&
		c.CacheTTL == o.CacheTTL && c.SubagentCacheTTL == o.SubagentCacheTTL
}

// KeyEnv is the variable c's key is read from: api_key_env, else the
// provider's own (provider.KeyEnv); "" when a key command gives the key
// or the provider takes none.
func (c Connection) KeyEnv() string {
	switch {
	case len(c.APIKeyCommand) > 0:
		return ""
	case c.APIKeyEnv != "":
		return c.APIKeyEnv
	}
	return provider.KeyEnv(c.Provider)
}

// ModelSettings is one entry of models as the session runs it.
type ModelSettings struct {
	// Name is the entry's name.
	Name string
	Connection
	// Model is the model id, Use what the entry is for.
	Model, Use string
	// Effort and Think are the entry's; empty and nil leave the
	// session's.
	Effort string
	Think  *bool
	// ContextWindow is the entry's window, 0 for the vendor's.
	ContextWindow int64
	// Source is the file that gave the entry.
	Source string
}

// entryName is an entry's name: a letter, then letters, digits, - and
// _, at most 64.
var entryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// reservedEntryNames were the roles a sub-agent's model argument took
// until the catalogue; no entry takes one, since a call naming it is
// refused rather than read as an entry.
var reservedEntryNames = []string{"main", "subagent"}

// maxUseBytes bounds an entry's use, a line in a tool's description.
const maxUseBytes = 300

// checkModels refuses a file's models whose entries are not each a
// model: the checks of one file, as the top level's fields get them
// (checkConnectionFields); Resolve checks the entries against each
// other and against the rest of the settings.
func checkModels(models map[string]ModelEntry) error {
	for _, name := range sortedKeys(models) {
		e := models[name]
		field := "models." + name
		switch {
		case !entryName.MatchString(name):
			return fmt.Errorf("models: %q is not a name: a letter, then letters, digits, - and _, at most 64", name)
		case slices.Contains(reservedEntryNames, name):
			return fmt.Errorf("%s: %s was a role and is no model's name; name the entry for the model", field, name)
		case e.Provider == "":
			return fmt.Errorf("%s.provider is required: one of %s", field, strings.Join(Providers, ", "))
		case !slices.Contains(Providers, e.Provider):
			return fmt.Errorf("%s.provider %q: want one of %s", field, e.Provider, strings.Join(Providers, ", "))
		case strings.TrimSpace(e.Model) == "" || strings.ContainsAny(e.Model, " \t\r\n"):
			return fmt.Errorf("%s.model is required: the provider's model id, with no spaces", field)
		case strings.TrimSpace(e.Use) == "":
			return fmt.Errorf("%s.use is required: when to use the model, which the main agent reads where it picks one", field)
		case len(e.Use) > maxUseBytes:
			return fmt.Errorf("%s.use: %d bytes; at most %d", field, len(e.Use), maxUseBytes)
		case e.Effort != "" && !slices.Contains(Efforts, e.Effort):
			return fmt.Errorf("%s.effort %q: want one of %s", field, e.Effort, strings.Join(Efforts, ", "))
		case e.ContextWindow < 0:
			return fmt.Errorf("%s.context_window: want a number of tokens, more than 0", field)
		}
		if err := checkDescription(e.Use); err != nil {
			return fmt.Errorf("%s.use: %w", field, err)
		}
		if err := checkConnectionFields(e.connection()); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	return nil
}

// checkConnectionFields refuses a connection field that is not one on
// its own: a URL, a variable's name, a command, a sign-in hint, a
// header's name, a cache lifetime. A file's top level and each of its
// entries get these checks.
func checkConnectionFields(c Connection) error {
	if c.BaseURL != "" {
		if err := checkBaseURL(c.BaseURL); err != nil {
			return err
		}
	}
	if c.APIKeyEnv != "" && !envName.MatchString(c.APIKeyEnv) {
		return fmt.Errorf("api_key_env: %q is not a variable name", c.APIKeyEnv)
	}
	if err := checkKeyCommand(c.APIKeyCommand); err != nil {
		return err
	}
	if err := checkKeyLogin(c.APIKeyLogin); err != nil {
		return err
	}
	if err := checkHeaderName("session_header", c.SessionHeader); err != nil {
		return err
	}
	if err := checkHeaderName("client_header", c.ClientHeader); err != nil {
		return err
	}
	if err := checkCacheTTL("cache_ttl", c.CacheTTL); err != nil {
		return err
	}
	return checkCacheTTL("subagent_cache_ttl", c.SubagentCacheTTL)
}

// checkConnection refuses a connection whose fields do not go together
// or do not suit its provider: the checks the top level's shorthand
// gets once the layers are folded, and each entry of models with
// prefix, "models.<name>.". source names where a field was set, for
// the message.
func checkConnection(prefix string, c Connection, source func(field string) string) error {
	if c.BaseURL != "" {
		if err := checkBaseURL(c.BaseURL); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if c.Provider != "ollama" && c.Provider != "openresponses" && c.Provider != "anthropic" {
			return fmt.Errorf("%sbase_url is for the ollama, openresponses and anthropic providers, not %s (%s); use provider openresponses for another server", prefix, c.Provider, source("base_url"))
		}
	}
	if c.Provider == "openresponses" && c.BaseURL == "" {
		if prefix != "" {
			return fmt.Errorf("%sbase_url is required: provider openresponses needs one", prefix)
		}
		return errors.New("provider openresponses needs a base_url")
	}
	if c.APIKeyEnv != "" {
		if !envName.MatchString(c.APIKeyEnv) {
			return fmt.Errorf("%sapi_key_env: %q is not a variable name", prefix, c.APIKeyEnv)
		}
		if c.Provider != "openresponses" {
			return fmt.Errorf("%sapi_key_env is for the openresponses provider, not %s (%s)", prefix, c.Provider, source("api_key_env"))
		}
	}
	if len(c.APIKeyCommand) > 0 {
		if err := checkKeyCommand(c.APIKeyCommand); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if c.Provider == "ollama" || c.Provider == "vertex" || c.Provider == "claude-cli" {
			return fmt.Errorf("%sapi_key_command is for a provider that takes a key, not %s (%s)", prefix, c.Provider, source("api_key_command"))
		}
		if c.APIKeyEnv != "" {
			return fmt.Errorf("%sapi_key_command (%s) and api_key_env (%s) are two sources for one key; set one", prefix, source("api_key_command"), source("api_key_env"))
		}
	}
	for _, h := range []struct{ field, name string }{{"session_header", c.SessionHeader}, {"client_header", c.ClientHeader}} {
		if h.name == "" {
			continue
		}
		if err := checkHeaderName(h.field, h.name); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if c.Provider == "vertex" || c.Provider == "claude-cli" {
			// vertex's requests are the Google client's, and
			// claude-cli's the claude CLI's: neither takes a header.
			return fmt.Errorf("%s%s is not supported by the %s provider (%s)", prefix, h.field, c.Provider, source(h.field))
		}
	}
	if c.SessionHeader != "" && strings.EqualFold(c.SessionHeader, c.ClientHeader) {
		return fmt.Errorf("%ssession_header and client_header both name %s; name two headers", prefix, c.SessionHeader)
	}
	for _, t := range []struct{ field, ttl string }{{"cache_ttl", c.CacheTTL}, {"subagent_cache_ttl", c.SubagentCacheTTL}} {
		if t.ttl == "" {
			continue
		}
		if err := checkCacheTTL(t.field, t.ttl); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if c.Provider != "anthropic" && c.Provider != "vertex" {
			return fmt.Errorf("%s%s is for Claude's prompt cache, on the anthropic or vertex provider, not %s (%s)", prefix, t.field, c.Provider, source(t.field))
		}
	}
	if c.APIKeyLogin != "" {
		if err := checkKeyLogin(c.APIKeyLogin); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if len(c.APIKeyCommand) == 0 {
			return fmt.Errorf("%sapi_key_login (%s) is for api_key_command, which is not set", prefix, source("api_key_login"))
		}
	}
	return nil
}

// shorthandFields are the top level's fields the catalogue replaces:
// beside models, each entry names its own provider and connection, and
// subagent_default names the sub-agents' entry.
var shorthandFields = []string{"provider", "base_url", "api_key_env", "api_key_command", "api_key_login", "session_header", "client_header", "cache_ttl", "subagent_cache_ttl"}

// resolveModels puts the catalogue in force on s: models, folded from
// the user's layers (src says which file gave each entry), and
// subagentDefault. With none, s is the shorthand and stays as it is.
// With some, model names the main entry, whose provider, id, connection
// and reasoning become s's top level, so what reads the shorthand reads
// the main entry; plan_model and act_model name entries of the main
// connection, resolved to their ids; and subagent_default, or a
// --subagent-model flag, names the sub-agents' entry.
func (s *Settings) resolveModels(models map[string]ModelEntry, src map[string]string, subagentDefault string, f Flags) error {
	if len(models) == 0 {
		if subagentDefault != "" {
			return fmt.Errorf("subagent_default %q names an entry of models, and your config has no models", subagentDefault)
		}
		return nil
	}
	names := sortedKeys(models)
	list := strings.Join(names, ", ")
	if from := s.Sources["subagent_model"]; from != "default" && from != "flag" {
		return fmt.Errorf("subagent_model (%s): name an entry in subagent_default", from)
	}
	for _, field := range shorthandFields {
		if from := s.Sources[field]; from != "default" {
			return fmt.Errorf("%s (%s): beside models, each entry names its own provider and connection; give %s in the entry", field, from, field)
		}
	}
	s.Models = map[string]ModelSettings{}
	byID := map[string]string{}
	for _, name := range names {
		e := models[name]
		m := ModelSettings{Name: name, Connection: e.connection(), Model: e.Model, Use: strings.TrimSpace(e.Use), Effort: e.Effort, Think: e.Think, ContextWindow: e.ContextWindow, Source: src[name]}
		from := func(string) string { return m.Source }
		if err := checkConnection("models."+name+".", m.Connection, from); err != nil {
			return err
		}
		// One id goes to one connection: the router sends a request by
		// its model, and agentturn's reasoning omission and the price
		// table key on the id too. An entry per effort on one
		// connection is fine.
		if other, ok := byID[e.Model]; ok {
			o := s.Models[other]
			if !o.Connection.Same(m.Connection) {
				return fmt.Errorf("models.%s and models.%s both name model %s on two connections; a model id goes to one connection, so give both the same connection or drop one", other, name, e.Model)
			}
			if o.ContextWindow != 0 && m.ContextWindow != 0 && o.ContextWindow != m.ContextWindow {
				return fmt.Errorf("models.%s and models.%s both name model %s with two context windows; give one", other, name, e.Model)
			}
		} else {
			byID[e.Model] = name
		}
		s.Models[name] = m
	}
	if s.Model == "" {
		return fmt.Errorf("model is required beside models: the entry the session runs, one of %s", list)
	}
	main, ok := s.Models[s.Model]
	if !ok {
		return fmt.Errorf("model %q (%s): not an entry of models; name one of %s", s.Model, s.Sources["model"], list)
	}
	s.MainEntry = main.Name
	s.Provider, s.Model = main.Provider, main.Model
	s.BaseURL, s.APIKeyEnv, s.APIKeyCommand, s.APIKeyLogin = main.BaseURL, main.APIKeyEnv, main.APIKeyCommand, main.APIKeyLogin
	s.SessionHeader, s.ClientHeader, s.CacheTTL, s.SubagentCacheTTL = main.SessionHeader, main.ClientHeader, main.CacheTTL, ""
	for _, field := range append([]string{"model"}, shorthandFields...) {
		s.Sources[field] = main.Source
	}
	// The entry's reasoning is its own over the files' top level; a
	// flag still says it for the run.
	if main.Effort != "" && f.Effort == nil {
		s.Effort = main.Effort
	}
	if main.Think != nil && f.Think == nil {
		s.Think = *main.Think
	}
	for _, pm := range []struct {
		field string
		v     *string
	}{{"plan_model", &s.PlanModel}, {"act_model", &s.ActModel}} {
		if *pm.v == "" {
			continue
		}
		e, ok := s.Models[*pm.v]
		if !ok {
			return fmt.Errorf("%s %q: not an entry of models; name one of %s", pm.field, *pm.v, list)
		}
		// Moving the main conversation to another connection is not
		// built yet: its history would go to another provider.
		if !e.Connection.Same(main.Connection) {
			return fmt.Errorf("%s %q: the entry is on another connection than model's (%s); plan mode moves the main model on its connection only", pm.field, *pm.v, main.Name)
		}
		*pm.v = e.Model
	}
	if s.Shadow != nil {
		for _, sm := range []struct {
			field string
			v     *string
		}{{"shadow.quick", &s.Shadow.Quick}, {"shadow.reason", &s.Shadow.Reason}} {
			e, ok := s.Models[*sm.v]
			if !ok {
				return fmt.Errorf("%s %q: not an entry of models; name one of %s", sm.field, *sm.v, list)
			}
			*sm.v = e.Model
		}
	}
	if f.SubagentModel != nil && *f.SubagentModel != "" {
		// --subagent-model names the sub-agents' entry for the run.
		subagentDefault = *f.SubagentModel
	}
	s.SubagentModel, s.Sources["subagent_model"] = "", "default"
	if subagentDefault != "" {
		if _, ok := s.Models[subagentDefault]; !ok {
			return fmt.Errorf("subagent_default %q: not an entry of models; name one of %s", subagentDefault, list)
		}
		s.SubagentDefault = subagentDefault
	}
	return nil
}

// Entry is the entry of s's models called name.
func (s Settings) Entry(name string) (ModelSettings, bool) {
	m, ok := s.Models[name]
	return m, ok
}

// EntryNames are s's entries' names, sorted.
func (s Settings) EntryNames() []string { return sortedKeys(s.Models) }

// ModelKeyEnvs are the variables the entries' keys are read from
// (Connection.KeyEnv), each once; none for the shorthand, whose key's
// variable is the provider's model's (provider.Model.KeyEnv). They are
// the models' alone, so no tool, server or launcher is handed one.
func (s Settings) ModelKeyEnvs() []string {
	var out []string
	for _, n := range s.EntryNames() {
		if v := s.Models[n].KeyEnv(); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// apiKeyEnvs are the variables api_key_env names: the top level's and
// each entry's, each once.
func (s Settings) apiKeyEnvs() []string {
	var out []string
	if s.APIKeyEnv != "" {
		out = append(out, s.APIKeyEnv)
	}
	for _, n := range s.EntryNames() {
		if v := s.Models[n].APIKeyEnv; v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
