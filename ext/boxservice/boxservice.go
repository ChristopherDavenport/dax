// Package boxservice is dax-service: it owns the service set, workspace-mcp/service
// (services, service_logs and service_restart), so the tools arrive under their own
// names and under the extension's rules. It builds no tool of its own: a workspace
// that serves the set (a box with services in its host config, the compose file the
// person wrote, or an executor or ssh remote that serves it) is claimed, and a
// session whose workspace does not serve it has none of its tools or text. Services are containers beside the place (a
// database, a queue) on a network with no route out, reached by name from the place,
// that live and die with it; a clone peer's place has instances of its own.
//
// The model names a service and never gives an image, a command or a file: what
// runs is the person's compose file, read by the place's maker. The set's contract is
// that a restart touches only the place's own throwaway service, which starts empty,
// so the rules allow it unasked wherever the set is served, by the tool's name in this
// set: a tool of the same name from another set (offered under a prefixed name) or
// from an MCP server is not allowed by them. The claim of
// each tool is the place it acts on (place:<id>) and its own subject
// (service:status, service:logs:<name>, service:restart:<name>).
package boxservice

import (
	"encoding/json"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source: extension:dax-service.
const Name = "dax-service"

// Tools are the service set's tools, as the model is offered them and a rule names them.
var Tools = []string{"services", "service_logs", "service_restart"}

// Rules are the rules the extension ships: services and service_logs read, and a
// restart by its subjects (service:restart:<name>, place:<id>) runs unasked: it
// only restarts a service of the place's own throwaway set, which starts empty.
// A user's ask or deny rule for a service tool still holds.
func Rules() policy.Rules {
	return policy.Rules{Allow: []string{"services", "service_logs", "service_restart(service:restart:*)", "service_restart(place:*)"}}
}

// subjectMatcher matches a rule's specifier against a claim's subject: a specifier
// that ends in :* is a prefix of it, any other is the whole.
func subjectMatcher(spec string, args json.RawMessage) bool {
	var m struct {
		Subject *string `json:"subject"`
	}
	if err := json.Unmarshal(args, &m); err != nil || m.Subject == nil {
		return false
	}
	if p, ok := strings.CutSuffix(spec, "*"); ok && strings.HasSuffix(p, ":") {
		return strings.HasPrefix(*m.Subject, p)
	}
	return *m.Subject == spec
}

// Instructions are what the model is told when the session has services: under 60 words.
const Instructions = "This place has services (a database, say) reachable by name, with no internet: services lists them. " +
	"service_restart starts one empty, losing its data. A check runs with fresh services of its own only if the box configuration names them for it; other checks run without services."

// Options say how the extension has the set.
type Options struct {
	// Offered no longer decides anything and is kept so programs built on dax
	// compile: the paragraph about services is given when the session has a tool of
	// the service set (Extension.InstructWhenBound), not on a guess made before the
	// workspace was dialed.
	Offered bool
}

// New is dax-service. Its tools are the service set (box.ServiceSetID,
// box.ServiceSetVersion); services and service_logs only read.
func New(o Options) extension.Extension {
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		origins[t] = toolview.Workspace
	}
	x := extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: box.ServiceSetID, Version: box.ServiceSetVersion},
		SetTools: Tools,
		ReadOnly: []string{"services", "service_logs"},
		Policy:   Rules(),
		Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"service_restart": {Match: subjectMatcher}}),
		Origins:  origins,
		// The calls drawn in the terminal client, from the record alone.
		Renderers: func(string) toolview.Renderers { return toolrender.Services() },
	}
	x.Instructions, x.InstructWhenBound = Instructions, true
	return x
}
