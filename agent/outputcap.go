package agent

// What one tool result sends the model is capped: what it returns stays
// in every later request until a fold. A result over its cap is cut by
// agenttool's harness.Cap, which puts the cap on the call's context
// first, so a tool that can fit its own result does (agenttool's
// OutputLimit), and sends the rest as its first and last halves with
// how much was left out between them. The whole is kept as a typed blob
// of the session's store, never in the user's repository or a remote
// workspace (#172), by agentkit's SessionOutputs, which the kit puts on
// every run: the result names it by an opaque output id, never by the
// blob's hash, an agentkit.output_kept entry of the session maps the id
// to the blob, its sidecar: reference a member of its own, which keeps
// the blob while the session is kept and which a redaction pass reads
// as structure, not as text it might leave. read_output takes only an
// id this session kept.

import (
	"context"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/harness"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// ownTools are dax's tools that bound what they return themselves, and
// so are not cut here: the file tools, the background tool, read_output
// itself, skill and memory's.
var ownTools = []string{"read", "write", "edit", "glob", "grep", "ls", "background", "read_output", "skill"}

// legacyOutputKeptNS is the namespace dax wrote its kept outputs' entries
// under before agentkit kept them (agentkit.OutputKeptNS since): a
// session recorded then still reads its outputs back.
const legacyOutputKeptNS = "dax.output_kept"

// newOutputs is the session's store of kept outputs.
func newOutputs() *agentkit.SessionOutputs {
	return &agentkit.SessionOutputs{AlsoRead: []string{legacyOutputKeptNS}}
}

// capOf is the most bytes a result of the tool called name sends the
// model: bash_max_output for bash, mcp_max_output for a tool that is
// not dax's own (an MCP server's, a sub-agent's, a peer's, another
// extension's), none for dax's own.
func (s *Session) capOf(name string) int {
	switch {
	case name == "bash":
		if s.opts.BashMaxOutput > 0 {
			return s.opts.BashMaxOutput
		}
		return config.DefaultBashMaxOutput
	case slices.Contains(ownTools, name) || strings.HasPrefix(name, "memory_"):
		return 0
	}
	if s.opts.ToolMaxOutput > 0 {
		return s.opts.ToolMaxOutput
	}
	return config.DefaultToolMaxOutput
}

// wrapTool is t as the session calls a tool: its images gated, its results cut,
// a task it hands back known by an ID of its own (taskids.go) and the
// task guidance, which names that ID, outermost, so no cap cuts it
// (taskguidewrap.go).
func (s *Session) wrapTool(t agenttool.Tool) agenttool.Tool {
	return withTaskGuide(s.taskIDs.wrap(s.capTool(s.imageGate(t))))
}

// capTool is t with its results cut to its cap (capOf); t itself for a
// tool with none.
func (s *Session) capTool(t agenttool.Tool) agenttool.Tool {
	if t == nil {
		return t
	}
	return harness.Cap(t, s.capOf(t.Name()))
}

// ToolOutput is the whole of a tool output the session cut and kept,
// by the output id the cut result names: only an id this session kept,
// in this process or, after a restart, by its record's entries; never a
// blob by its hash, nor another session's output.
func (s *Session) ToolOutput(ctx context.Context, id string) ([]byte, error) {
	if rec := s.Kit.Recorder(); rec != nil {
		ctx = agentkit.ContextWithRecorder(ctx, rec)
	}
	return s.outs.Read(ctx, id)
}
