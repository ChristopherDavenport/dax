package boxplace

import (
	"fmt"
	"maps"
	"slices"

	ecochecks "github.com/ChristopherDavenport/agentecosystem/checks"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/command"
	"github.com/ChristopherDavenport/workspace-mcp/language"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// boxChecks are the box server's checks (package box's Check) for the checks
// of a resolved box: the user's own plans, converted field by field. The box
// validates them again, with the restore grammar, when its server is made.
func boxChecks(cs map[string]boxconfig.Check) map[string]box.Check {
	if len(cs) == 0 {
		return nil
	}
	out := make(map[string]box.Check, len(cs))
	for name, c := range cs {
		p := agentworkspace.Plan{
			Build:          planCommands(c.Plan.Build),
			Run:            planCommands(c.Plan.Run),
			Restore:        append([]string(nil), c.Plan.Restore...),
			Remove:         append([]string(nil), c.Plan.Remove...),
			TimeoutSeconds: c.Plan.TimeoutSeconds,
			MaxOutputBytes: c.Plan.MaxOutputBytes,
		}
		if c.Plan.Baseline != nil {
			p.Baseline = &agentworkspace.Baseline{Build: planCommands(c.Plan.Baseline.Build)}
		}
		out[name] = box.Check{Plan: p, RefuseWrites: c.RefuseWrites, Description: c.Description, Services: slices.Clone(c.Services)}
	}
	return out
}

func planCommands(cmds []boxconfig.PlanCommand) []agentworkspace.PlanCommand {
	if len(cmds) == 0 {
		return nil
	}
	out := make([]agentworkspace.PlanCommand, len(cmds))
	for i, c := range cmds {
		out[i] = agentworkspace.PlanCommand{Argv: append([]string(nil), c.Argv...), Dir: c.Dir}
		if len(c.Env) > 0 {
			out[i].Env = maps.Clone(c.Env)
		}
	}
	return out
}

// LanguageServers are the ecosystems whose language servers the place may run,
// as workspace-mcp's language.Resolve gives them (sorted, "all" expanded): the
// profile's own list, else the host's. None, the default, offers no language
// tools. A name that is no ecosystem with a shipped server is refused, saying
// which profile named it.
func LanguageServers(r boxconfig.Resolved) ([]string, error) {
	names, err := language.Resolve(r.LanguageServers)
	if err != nil {
		return nil, fmt.Errorf("box: profile %q: language_servers: %w", r.Profile, err)
	}
	return names, nil
}

// EcosystemChecks are the ecosystems whose checks the box derives, as the library takes
// them ("all" stands for every shipped one): the profile's, else the host's, else all.
// A name no checks are shipped for is refused, naming the profile.
func EcosystemChecks(r boxconfig.Resolved) ([]string, error) {
	for _, n := range r.EcosystemChecks {
		if _, ok := ecochecks.Shipped()[n]; !ok && n != "all" {
			return nil, fmt.Errorf("box: profile %q: ecosystem_checks: no checks are shipped for %q", r.Profile, n)
		}
	}
	return r.EcosystemChecks, nil
}

// checkError tells the person the full text of a maker error that a check's
// result gave the model as a reference alone.
func checkError(say func(string)) func(ref string, err error) {
	return func(ref string, err error) {
		say(fmt.Sprintf("box check: %s: %q", ref, err.Error()))
	}
}

// serviceConfig is the library's services config for a resolved box's, nil for none.
func serviceConfig(s *boxconfig.Services) *command.ServicesConfig {
	if s == nil {
		return nil
	}
	return &command.ServicesConfig{File: s.File, Images: slices.Clone(s.Images), ReadySeconds: s.ReadySeconds, VolumeBytes: s.VolumeBytes, Max: s.Max}
}
