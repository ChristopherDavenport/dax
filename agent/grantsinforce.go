package agent

// Which of the grants kept for the project are in force. A rule of an MCP
// server's tool holds only while the server that has the name is the one
// it was granted for (grantservers.go), and servers come and go after the
// session opens (/mcp add, /mcp remove, an editor's), so it is decided
// again each time, here alone: for the policy's source dax:saved, which
// event consent goes by too, for the A2A callers' engine and for
// Env.Rules.

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/dax/policy"
)

// heldGrant is a kept rule that is not in force though a server has its
// name, or it records none: unrecorded says it was saved with no server,
// and otherwise another server has the name now.
type heldGrant struct {
	rule       string
	unrecorded bool
}

// grantsInForce is the rules of kept that are in force with servers, the
// MCP servers the session has by name (nil for one it cannot identify),
// and those held back. A rule of no MCP server's tool is in force; one in
// allow that can name an MCP server's tool records no server and is held
// back, a hand-written mcp__x__* among them; one in mcp is in force while
// its server has the name, and is not spoken of while no server has it.
func grantsInForce(kept keptGrants, servers map[string]*grantServer) (inForce []string, held []heldGrant) {
	var unrecorded, moved []string
	for _, r := range kept.allow {
		if namesMCPTool(r) {
			unrecorded = append(unrecorded, r)
			continue
		}
		inForce = append(inForce, r)
	}
	for _, g := range kept.mcp {
		name, ok := serverOfRule(g.Rule)
		if !ok {
			continue
		}
		switch now, has := servers[name]; {
		case !has:
		case now != nil && *now == g.Server:
			inForce = append(inForce, g.Rule)
		default:
			moved = append(moved, g.Rule)
		}
	}
	// A rule kept for several servers is held back only while none of
	// them has the name.
	said := map[string]bool{}
	for _, r := range inForce {
		said[r] = true
	}
	for i, r := range slices.Concat(moved, unrecorded) {
		if !said[r] {
			said[r] = true
			held = append(held, heldGrant{rule: r, unrecorded: i >= len(moved)})
		}
	}
	return inForce, held
}

// identities is which server each name is of now.
func (s *Session) identities() map[string]*grantServer {
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	return maps.Clone(s.mcpIDs)
}

// heldLine is the one line a session says at its start of the rules of
// held that file keeps and it holds back, and why; "" for none. A rule
// given, which the session's options allow, is not held from it.
func heldLine(held []heldGrant, given []string, file string) string {
	var unrecorded, moved []string
	for _, h := range held {
		switch {
		case slices.Contains(given, h.rule):
		case h.unrecorded:
			unrecorded = append(unrecorded, h.rule)
		default:
			moved = append(moved, h.rule)
		}
	}
	var why []string
	if len(unrecorded) > 0 {
		why = append(why, "no server recorded: "+strings.Join(unrecorded, ", "))
	}
	if len(moved) > 0 {
		why = append(why, "another server has the name now: "+strings.Join(moved, ", "))
	}
	if why == nil {
		return ""
	}
	return view.CleanLine("saved grants held back, so you will be asked (" + strings.Join(why, "; ") + "). \"Yes, always\" keeps a tool's for the server that has the name; to allow a rule by name, as before, write it in policy.allow of your config. They are in " + file + ", and /permissions lists those with no server")
}

// savedRules are the saved rules in force now: given, the session's
// options', by name as they give them, and those of kept in force.
func (s *Session) savedRules(given []string, kept keptGrants) []string {
	inForce, _ := grantsInForce(kept, s.identities())
	out := slices.Clone(given)
	for _, r := range inForce {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	// One with a specifier on a tool of an older dax, which has no matcher, would
	// stop the session, and nobody wrote it.
	return slices.DeleteFunc(out, func(r string) bool {
		tool, _, spec := strings.Cut(r, "(")
		return spec && s.modes.matched != nil && !s.modes.matched(tool)
	})
}

// applySaved puts the saved rules in force into the session's policy, and
// into the A2A callers', which reads them too. s.modes.mu is held, and the
// session has a policy.
func (s *Session) applySaved(ctx context.Context, eng *agentpolicy.Engine, why string) error {
	st := s.modes.settings
	st.Saved = s.savedRules(s.modes.given, s.modes.kept)
	p, err := policy.Build(*st)
	if err != nil {
		return err
	}
	if err := eng.SetPolicy(ctx, p, why); err != nil {
		return err
	}
	if peers := s.modes.peers; peers != nil {
		pp, err := peerPolicy(*st)
		if err != nil {
			return err
		}
		return peers.SetPolicy(ctx, pp, why)
	}
	return nil
}

// serversChanged decides the grants again, the session's and the saved
// ones, after an MCP server came or went, and changes what is in force
// when they differ. came is the name of the server that came, "" for
// none.
func (s *Session) serversChanged(ctx context.Context, why, came string) error {
	if s.Kit == nil || s.Kit.Engine() == nil {
		return nil
	}
	if err := s.regrantServers(context.WithoutCancel(ctx), came); err != nil {
		return err
	}
	s.modes.mu.Lock()
	defer s.modes.mu.Unlock()
	if s.modes.settings == nil || slices.Equal(s.modes.settings.Saved, s.savedRules(s.modes.given, s.modes.kept)) {
		return nil
	}
	return s.applySaved(context.WithoutCancel(ctx), s.Kit.Engine(), why)
}
