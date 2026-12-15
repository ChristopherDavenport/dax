package agent

// This file is the tools of a tool set no extension of the session
// claims. An executor may offer such a set (a harness's own, say, beside
// the standard set); its tools are offered under a prefixed name,
// `<prefix>__<tool>`, where the prefix is the set's ID with every
// character outside [a-zA-Z0-9_-] replaced by `_`. They belong to no
// extension, so no extension's rules, matchers, renderers or read-only
// list apply: the policy asks about each call unless the user's rules
// name the tool, as it does for an MCP server's tool.

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// unclaimedPrefix is the prefix of a tool of a set no extension claims:
// the set's ID with each character outside [a-zA-Z0-9_-] replaced by
// `_`, so the set acme/lint offers check as acme_lint__check.
func unclaimedPrefix(set string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return '_'
	}, set)
}

// unclaimedName is the name a tool of the set with the executor's name
// tool is offered under, when no extension of the session claims the set.
func unclaimedName(set, tool string) string {
	return unclaimedPrefix(set) + "__" + tool
}

// unclaimedNameRule is what an unclaimed tool's name, its set's prefix
// included, must be. A tool named `*` would make "yes, always" save an
// allow glob, which the policy refuses over these names, so no later
// session would start; a long or dotted name breaks a provider's limit.
const unclaimedNameRule = "a tool's name must be 1 to 64 letters, digits, _ or -, its set's prefix included"

var unclaimedNameRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// checkUnclaimedName refuses the executor's name tool of set, when it is
// offered under its prefix and the result breaks unclaimedNameRule. An
// empty tool name is refused too: its prefixed name is the prefix and
// `__`, which the rule's characters take.
func checkUnclaimedName(set, tool string) error {
	if tool != "" && unclaimedNameRE.MatchString(unclaimedName(set, tool)) {
		return nil
	}
	return fmt.Errorf("set %s: tool %q: %s", set, tool, unclaimedNameRule)
}

// renaming is the executor as the session binds it. Its tools of a set
// no extension claims are listed under unclaimedName, and a call of such
// a name, its facts, its replay and its resume go to the executor under
// the tool's own name, so the executor's record, facts and stamp handling
// are those of any executor tool. Every other tool is listed as the
// executor lists it. It is the binding's only: the executor is the
// caller's, and the caller closes it.
type renaming struct {
	connect.Executor
	// claimed are the IDs of the sets the session's extensions claim;
	// the tools of any other set are renamed.
	claimed map[string]bool
	// hidden are the IDs of the sets the session keeps out of its tools
	// (ExecutorOptions.Hide): Tools lists none of their tools, so they are
	// neither renamed nor checked nor counted, and the model is never
	// offered them.
	hidden map[string]bool
	// own maps each renamed name to the executor's name for the tool. It
	// is filled by Tools, which connect.Bind calls once, before any call.
	own map[string]string
}

// newRenaming is x with the tools of the sets not in claimed renamed.
func newRenaming(x connect.Executor, claimed map[string]bool) *renaming {
	return &renaming{Executor: x, claimed: claimed, own: map[string]string{}}
}

// Tools implements connect.Executor: x's tools, those of an unclaimed
// set under their prefixed names, and not those of a hidden set.
func (r *renaming) Tools(ctx context.Context) ([]connect.Tool, error) {
	tools, err := r.Executor.Tools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]connect.Tool, 0, len(tools))
	for _, t := range tools {
		if r.hidden[t.Set] {
			continue
		}
		if !r.claimed[t.Set] {
			orig := t.Name()
			if err := checkUnclaimedName(t.Set, orig); err != nil {
				return nil, err
			}
			name := unclaimedName(t.Set, orig)
			d := *t.Definition
			d.Name = name
			t.Definition = &d
			r.own[name] = orig
		}
		out = append(out, t)
	}
	return out, nil
}

// back is c with the executor's name for its tool.
func (r *renaming) back(c connect.Call) connect.Call {
	c.Tool = r.orig(c.Tool)
	return c
}

// orig is the executor's name for the tool named name.
func (r *renaming) orig(name string) string {
	if o, ok := r.own[name]; ok {
		return o
	}
	return name
}

// Facts implements connect.Executor.
func (r *renaming) Facts(ctx context.Context, c connect.Call) (agenttool.Facts, error) {
	f, err := r.Executor.Facts(ctx, r.back(c))
	return r.ownFacts(c.Tool, f), err
}

// ownFacts is f, the facts of a call of the renamed tool name, with the
// calls that name the tool by the executor's name made the tool itself.
// A claim names its own tool by the executor's name, which the session
// does not offer, so the policy would read it as a tool no rule names and
// ask. In agenttool an empty FactCall.Tool is the claiming tool, which is
// the renamed one a rule names. A claim of a tool the session did not
// rename is as the executor gave it.
func (r *renaming) ownFacts(name string, f agenttool.Facts) agenttool.Facts {
	orig, ok := r.own[name]
	if !ok || f.Calls == nil {
		return f
	}
	calls := make([]agenttool.FactCall, len(f.Calls))
	for i, fc := range f.Calls {
		if fc.Tool == orig {
			fc.Tool = ""
		}
		calls[i] = fc
	}
	f.Calls = calls
	return f
}

// Replay implements connect.Executor.
func (r *renaming) Replay(ctx context.Context, c connect.Call) agenttool.Replay {
	return r.Executor.Replay(ctx, r.back(c))
}

// Call implements connect.Executor.
func (r *renaming) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	return r.Executor.Call(ctx, r.back(c))
}

// BatchFacts implements connect.Batcher, always, so that a Set reads a
// response's claims through it: in one request when the executor is a
// Batcher, and one call at a time through Facts when it is not, which is
// what a Set does with an executor that is not one.
func (r *renaming) BatchFacts(ctx context.Context, calls []connect.Call) ([]agenttool.Facts, []error, error) {
	back := make([]connect.Call, len(calls))
	for i, c := range calls {
		back[i] = r.back(c)
	}
	if b, ok := r.Executor.(connect.Batcher); ok {
		facts, errs, err := b.BatchFacts(ctx, back)
		for i := range min(len(facts), len(calls)) {
			facts[i] = r.ownFacts(calls[i].Tool, facts[i])
		}
		return facts, errs, err
	}
	facts, errs := make([]agenttool.Facts, len(back)), make([]error, len(back))
	for i, c := range back {
		facts[i], errs[i] = r.Executor.Facts(ctx, c)
		facts[i] = r.ownFacts(calls[i].Tool, facts[i])
	}
	return facts, errs, nil
}

// ResumeTask implements connect.TaskResumer, always. An executor that is
// not one finds no task, which is agenttool.ErrTaskLost, as an executor
// that cannot find a task says.
func (r *renaming) ResumeTask(ctx context.Context, tool string, started agenttool.Background) (agenttool.Task, error) {
	if tr, ok := r.Executor.(connect.TaskResumer); ok {
		return tr.ResumeTask(ctx, r.orig(tool), started)
	}
	return nil, agenttool.ErrTaskLost
}

// checkUnclaimed refuses a tool of an unclaimed set whose name is one the
// session already has: an extension's tool, alias or owned name
// (claimed, which names the extension), or another unclaimed set's tool
// (owners, which names its set), or one that would look like an MCP
// server's (mcp__). A name that passes is recorded in owners. Both names
// of a collision are in the error.
func checkUnclaimed(claimed, owners map[string]string, t connect.Bound) error {
	name := t.Name()
	low := strings.ToLower(name)
	switch {
	case strings.HasPrefix(low, mcpPrefixLower):
		return fmt.Errorf("set %s: tool %q is named under its set's prefix, and mcp__ names an MCP server's tools; rename the set", t.Set, name)
	case claimed[low] != "":
		return fmt.Errorf("set %s: tool %q is named under its set's prefix, and extension %s has that name; rename the set or the extension's tool", t.Set, name, claimed[low])
	case owners[low] != "":
		return fmt.Errorf("set %s: tool %q is named under its set's prefix, and set %s has that name; rename one of the sets", t.Set, name, owners[low])
	}
	owners[low] = t.Set
	return nil
}
