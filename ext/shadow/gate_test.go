package shadow

import (
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/policy"
)

func TestTheGate(t *testing.T) {
	g := gate{reads: map[string]bool{"read": true}, edits: map[string]bool{"write": true, "edit": true}, delegates: map[string]bool{"agent_send": true}, made: func(name string) bool { return name == "box" }}
	by := func(source, tool, spec string) agentpolicy.Allowed {
		return agentpolicy.Allowed{Rule: &agentpolicy.Rule{Tool: tool, Spec: spec, Source: agentpolicy.Source{Name: source}}}
	}
	coding, fallback := policy.SourceExtension("dax-coding"), agentpolicy.Allowed{}
	allowed := func(tool string, as ...agentpolicy.Allowed) agentpolicy.Verdict {
		return agentpolicy.Verdict{CallID: "c", Tool: tool, Action: agentturn.Allow, By: agentpolicy.ByPolicy, AllowedBy: as}
	}
	asks := agentpolicy.Verdict{CallID: "c", Tool: "bash", Action: agentturn.Defer, By: agentpolicy.ByPolicy}
	with := func(v agentpolicy.Verdict, change func(*agentpolicy.Verdict)) agentpolicy.Verdict {
		change(&v)
		return v
	}
	rule := &agentpolicy.Rule{Tool: "bash", Spec: "git push:*"}
	for _, tt := range []struct {
		name string
		v    agentpolicy.Verdict
		want bool
	}{
		// Kept: the judges never hear of these.
		{"a grant", agentpolicy.Verdict{Tool: "bash", Action: agentturn.Allow, Grant: agentpolicy.KindGrant}, false},
		{"a refusal", agentpolicy.Verdict{CallID: "c", Tool: "bash", Action: agentturn.Block}, false},
		{"a rule's ask", with(asks, func(v *agentpolicy.Verdict) { v.Rule = rule }), false},
		{"a hook's ask", with(asks, func(v *agentpolicy.Verdict) { v.Hooked = true }), false},
		{"a tool that looks, by the fallback", allowed("read", fallback), false},
		{"an edit, by the fallback", allowed("edit", fallback), false},
		{"an edit that is asked about", with(asks, func(v *agentpolicy.Verdict) { v.Tool = "edit" }), false},
		{"delegation, by the fallback", allowed("agent_send", fallback), false},
		{"a made workspace's tool", allowed("mcp__box__bash", by(policy.SourceSession, "mcp__box__*", "")), false},
		{"a box's tool", allowed("bash", by(policy.SourceBox, "bash", "")), false},
		{"a confined call", allowed("bash", agentpolicy.Allowed{Rule: rule, Confined: true}), false},
		{"a command that looks", allowed("bash", by(coding, "bash", "git status:*")), false},
		{"commands that look", allowed("bash", by(coding, "bash", "cd:*"), by(coding, "bash", "git status:*")), false},
		{"the person's exact command", allowed("bash", by(policy.SourceUser, "bash", "make test")), false},
		{"a kept exact command, after one that looks", allowed("bash", by(coding, "bash", "cd:*"), by(policy.SourceSaved, "bash", "make test")), false},
		{"one MCP tool by its name", allowed("mcp__gh__get_me", by(policy.SourceUser, "mcp__gh__get_me", "")), false},
		{"a person's answer", with(allowed("bash"), func(v *agentpolicy.Verdict) { v.By = agentpolicy.ByHuman }), false},

		// Sent.
		{"the fallback's ask, whatever is answered", asks, true},
		{"the fallback's allow", allowed("bash", fallback), true},
		{"a command that looks, and one the fallback allows", allowed("bash", by(coding, "bash", "cd:*"), fallback), true},
		{"a broad rule", allowed("bash", by(policy.SourceUser, "bash", "make:*")), true},
		{"a bare rule", allowed("bash", by(policy.SourceUser, "bash", "")), true},
		{"a whole server", allowed("mcp__gh__create_issue", by(policy.SourceUser, "mcp__gh__*", "")), true},
		{"a server named as a made workspace begins", allowed("mcp__boxes__bash", fallback), true},
		{"a skill's grant of an exact command", allowed("bash", by("skill:deploy", "bash", "make deploy")), true},
		{"a hook's allow, whoever it names", with(allowed("bash"), func(v *agentpolicy.Verdict) { v.Hooked, v.By = true, agentpolicy.ByHuman }), true},
		{"an allow nothing explains", allowed("bash"), true},
		{"a held call, by what allowed it", with(allowed("bash", fallback), func(v *agentpolicy.Verdict) { v.Action, v.Held = agentturn.Defer, true }), true},
	} {
		if got := g.sends(tt.v); got != tt.want {
			t.Errorf("%s: sent %v, want %v", tt.name, got, tt.want)
		}
	}
	held := with(allowed("bash", by(coding, "bash", "git status:*")), func(v *agentpolicy.Verdict) { v.Action, v.Held = agentturn.Defer, true })
	if g.sends(held) {
		t.Error("a held call a kept rule allowed is sent")
	}
}
