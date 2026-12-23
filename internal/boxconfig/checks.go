package boxconfig

// The box host config's checks: named plans the model may run by name, over a
// throwaway place derived from the session's tree (workspace-mcp's package box,
// the set workspace-mcp/check). The types mirror the library's JSON shape, since
// this package holds the standard library alone; internal/boxplace converts them
// and the library validates them again, with the restore grammar, when the box
// server is made. The config is the user's file, outside the project, so the
// model never writes a plan.

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Bounds on a config's checks: the config is the user's, but a typo should not
// make a place that is too large to read.
const (
	MaxChecks          = 16        // checks in one scope (the host's, a profile's)
	MaxPlanCommands    = 32        // commands of one step
	MaxArgv            = 64        // words of one command
	MaxArgBytes        = 4096      // bytes of one word, a path or an environment value
	MaxEnv             = 32        // environment entries of one command
	MaxPatterns        = 64        // restore or remove patterns of one plan
	MaxCheckDescBytes  = 200       // the library's bound of a check's description
	MaxPlanTimeout     = 24 * 3600 // seconds a plan may be given
	MaxPlanOutput      = 1 << 30   // bytes of output a plan may be given
	MaxCheckKeptRuns   = 64        // runs' output kept for each place
	MaxCheckClipBytes  = 64 << 10  // bytes of a command's output a result carries
	checkNameMaxLength = 32
)

// checkName is what a check may be called, as the library has it.
var checkName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Check is one named check: a plan, and whether the box refuses the model's
// writes to the paths the plan restores.
type Check struct {
	Plan         Plan   `json:"plan"`
	RefuseWrites bool   `json:"refuse_writes,omitempty"`
	Description  string `json:"description,omitempty"`
	// Services names the services (the config's compose file) the check's runs get,
	// fresh for each run; the config must have services.
	Services []string `json:"services,omitempty"`
}

// Plan is what a check runs: a build step, a run step and the layout of the
// tree they run over. Every path is relative to the place's location.
type Plan struct {
	Baseline       *Baseline     `json:"baseline,omitempty"`
	Build          []PlanCommand `json:"build,omitempty"`
	Run            []PlanCommand `json:"run"`
	Restore        []string      `json:"restore,omitempty"`
	Remove         []string      `json:"remove,omitempty"`
	TimeoutSeconds int           `json:"timeout_seconds,omitempty"`
	MaxOutputBytes int64         `json:"max_output_bytes,omitempty"`
}

// Baseline names commands that fill the build caches at the pin.
type Baseline struct {
	Build []PlanCommand `json:"build"`
}

// PlanCommand is an argument list, never a shell line, the directory it runs in
// and the environment it has beyond the place's.
type PlanCommand struct {
	Argv []string          `json:"argv"`
	Dir  string            `json:"dir,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

// mergeChecks are the checks a session of profile p has: the host's, each
// replaced by the profile's own of the same name.
func (h HostConfig) mergeChecks(p Profile) map[string]Check {
	if len(h.Checks) == 0 && len(p.Checks) == 0 {
		return nil
	}
	out := make(map[string]Check, len(h.Checks)+len(p.Checks))
	for n, c := range h.Checks {
		out[n] = c
	}
	for n, c := range p.Checks {
		out[n] = c
	}
	return out
}

// checkChecks refuses a scope's checks that are not well formed: field names
// the scope ("checks" or "profiles.x.checks").
func checkChecks(field string, cs map[string]Check) error {
	if len(cs) > MaxChecks {
		return fmt.Errorf("%s: %d checks; at most %d", field, len(cs), MaxChecks)
	}
	for _, name := range sortedNames(cs) {
		at := field + "." + name
		if !checkName.MatchString(name) {
			return fmt.Errorf("%s: a check's name is lower-case letters, digits, - and _, starting with a letter, at most %d bytes", at, checkNameMaxLength)
		}
		c := cs[name]
		if len(c.Description) > MaxCheckDescBytes {
			return fmt.Errorf("%s.description: %d bytes; at most %d", at, len(c.Description), MaxCheckDescBytes)
		}
		for _, r := range c.Description {
			if unicode.IsControl(r) {
				return fmt.Errorf("%s.description: one line with no control character", at)
			}
		}
		if err := checkPlan(at+".plan", c.Plan); err != nil {
			return err
		}
		if c.RefuseWrites && len(c.Plan.Restore) == 0 {
			return fmt.Errorf("%s.refuse_writes: the plan restores no path, so there is nothing to refuse writes to", at)
		}
	}
	return nil
}

func checkPlan(field string, p Plan) error {
	if len(p.Run) == 0 {
		return fmt.Errorf("%s.run: at least one command", field)
	}
	if err := checkCommands(field+".build", p.Build); err != nil {
		return err
	}
	if err := checkCommands(field+".run", p.Run); err != nil {
		return err
	}
	if p.Baseline != nil {
		if err := checkCommands(field+".baseline.build", p.Baseline.Build); err != nil {
			return err
		}
	}
	for _, l := range []struct {
		name string
		pats []string
	}{{"restore", p.Restore}, {"remove", p.Remove}} {
		if len(l.pats) > MaxPatterns {
			return fmt.Errorf("%s.%s: %d patterns; at most %d", field, l.name, len(l.pats), MaxPatterns)
		}
		for _, pat := range l.pats {
			if pat == "" || len(pat) > MaxArgBytes || strings.ContainsRune(pat, 0) {
				return fmt.Errorf("%s.%s: %q is not a pattern", field, l.name, pat)
			}
		}
	}
	if p.TimeoutSeconds < 0 || p.TimeoutSeconds > MaxPlanTimeout {
		return fmt.Errorf("%s.timeout_seconds %d: between 0 and %d", field, p.TimeoutSeconds, MaxPlanTimeout)
	}
	if p.MaxOutputBytes < 0 || p.MaxOutputBytes > MaxPlanOutput {
		return fmt.Errorf("%s.max_output_bytes %d: between 0 and %d", field, p.MaxOutputBytes, int64(MaxPlanOutput))
	}
	return nil
}

func checkCommands(field string, cmds []PlanCommand) error {
	if len(cmds) > MaxPlanCommands {
		return fmt.Errorf("%s: %d commands; at most %d", field, len(cmds), MaxPlanCommands)
	}
	for i, c := range cmds {
		at := fmt.Sprintf("%s[%d]", field, i)
		if len(c.Argv) == 0 || c.Argv[0] == "" {
			return fmt.Errorf("%s.argv: the program and its arguments, as a list; it is not a shell line", at)
		}
		if len(c.Argv) > MaxArgv {
			return fmt.Errorf("%s.argv: %d words; at most %d", at, len(c.Argv), MaxArgv)
		}
		for _, a := range c.Argv {
			if len(a) > MaxArgBytes || strings.ContainsRune(a, 0) {
				return fmt.Errorf("%s.argv: a word of %d bytes or with a NUL", at, len(a))
			}
		}
		if c.Dir != "" && (len(c.Dir) > MaxArgBytes || !filepath.IsLocal(c.Dir) || filepath.Clean(c.Dir) != c.Dir) {
			return fmt.Errorf("%s.dir %q: a clean path inside the place", at, c.Dir)
		}
		if len(c.Env) > MaxEnv {
			return fmt.Errorf("%s.env: %d entries; at most %d", at, len(c.Env), MaxEnv)
		}
		for k, v := range c.Env {
			if k == "" || strings.ContainsAny(k, "=\x00") || len(k) > MaxArgBytes || len(v) > MaxArgBytes || strings.ContainsRune(v, 0) {
				return fmt.Errorf("%s.env %q: a name and a value", at, k)
			}
		}
	}
	return nil
}

// MaxLanguageServers bounds language_servers_max and the list's length.
const MaxLanguageServers = 16

// languageName is an ecosystem's name as the library's serve takes it, or all.
var languageName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// checkLanguage refuses a language_servers list that names what is not an
// ecosystem's name and a cap out of its bounds; prefix names the scope
// ("profiles.x.", or "" for the host's). Whether an ecosystem has a server is
// the library's to say (internal/boxplace).
func checkLanguage(prefix string, servers []string, max int) error {
	if len(servers) > MaxLanguageServers {
		return fmt.Errorf("%slanguage_servers: %d names; at most %d", prefix, len(servers), MaxLanguageServers)
	}
	for _, n := range servers {
		if !languageName.MatchString(n) {
			return fmt.Errorf("%slanguage_servers: %q is not an ecosystem's name (lower-case letters, digits and -), or all", prefix, n)
		}
	}
	if max < 0 || max > MaxLanguageServers {
		return fmt.Errorf("%slanguage_servers_max %d: between 0 (the default) and %d", prefix, max, MaxLanguageServers)
	}
	if max > 0 && len(servers) == 0 {
		return fmt.Errorf("%slanguage_servers_max is set but language_servers names none", prefix)
	}
	return nil
}

// DefaultPeersMax is peers_max where neither the host nor the profile sets it,
// and MaxPeers bounds it.
const (
	DefaultPeersMax = 8
	MaxPeers        = 16
)

// checkPeersMax refuses a peers_max out of its bounds.
func checkPeersMax(prefix string, n int) error {
	if n < 0 || n > MaxPeers {
		return fmt.Errorf("%speers_max %d: between 0 (the default, %d) and %d", prefix, n, DefaultPeersMax, MaxPeers)
	}
	return nil
}

// checkCheckSettings refuses a host's check_kept_runs and check_clip_bytes that
// are negative or past their bounds.
func (h HostConfig) checkCheckSettings() error {
	if h.CheckKeptRuns < 0 || h.CheckKeptRuns > MaxCheckKeptRuns {
		return fmt.Errorf("check_kept_runs %d: between 0 (the default) and %d", h.CheckKeptRuns, MaxCheckKeptRuns)
	}
	if h.CheckClipBytes < 0 || h.CheckClipBytes > MaxCheckClipBytes {
		return fmt.Errorf("check_clip_bytes %d: between 0 (the default) and %d", h.CheckClipBytes, MaxCheckClipBytes)
	}
	return checkChecks("checks", h.Checks)
}

// EcosystemChecks is the config's ecosystem_checks: which ecosystems' checks the box
// derives from the place's projects, with no config. In the file it is "all" (the default
// when it is absent), "off", or a list of ecosystem names.
type EcosystemChecks struct {
	set   bool
	names []string
}

// UnmarshalJSON reads a string or a list of strings.
func (e *EcosystemChecks) UnmarshalJSON(b []byte) error {
	e.set = true
	var one string
	if json.Unmarshal(b, &one) == nil {
		e.names = []string{one}
		return nil
	}
	if err := json.Unmarshal(b, &e.names); err != nil {
		return errors.New(`ecosystem_checks is "all", "off" or a list of ecosystems`)
	}
	return nil
}

// MarshalJSON is the form the file had.
func (e EcosystemChecks) MarshalJSON() ([]byte, error) {
	if !e.set || len(e.names) == 1 {
		return json.Marshal(e.Enabled()[:min(1, len(e.Enabled()))])
	}
	return json.Marshal(e.names)
}

// IsZero says the field was not given, so a profile that leaves it out has the host's.
func (e EcosystemChecks) IsZero() bool { return !e.set }

// Given says the file named a value.
func (e EcosystemChecks) Given() bool { return e.set }

// Enabled are the ecosystems to derive checks for, "all" among them for every shipped
// one: all when the field was not given, none when it is "off" or an empty list.
func (e EcosystemChecks) Enabled() []string {
	switch {
	case !e.set:
		return []string{"all"}
	case len(e.names) == 1 && e.names[0] == "off", len(e.names) == 0:
		return nil
	}
	return slices.Clone(e.names)
}

// checkShape refuses a value that is not "all", "off" or a list of ecosystem names. That
// a name has checks shipped is the library's to say (internal/boxplace).
func (e EcosystemChecks) checkShape(prefix string) error {
	if !e.set {
		return nil
	}
	if len(e.names) > MaxLanguageServers {
		return fmt.Errorf("%secosystem_checks: %d names; at most %d", prefix, len(e.names), MaxLanguageServers)
	}
	for _, n := range e.names {
		switch {
		case n == "off" && len(e.names) > 1:
			return fmt.Errorf(`%secosystem_checks: "off" is not a name in a list`, prefix)
		case !languageName.MatchString(n):
			return fmt.Errorf("%secosystem_checks: %q is not an ecosystem's name, all or off", prefix, n)
		}
	}
	return nil
}

// NewEcosystemChecks is the value for names, as the file would give them: for a program
// that builds a config.
func NewEcosystemChecks(names ...string) EcosystemChecks {
	return EcosystemChecks{set: true, names: names}
}
