package a2a_test

import (
	"strings"
	"testing"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// agent_create and agent_send say what a model needs to give an agent side work:
// the default tools, the looking tools for an investigation, what a peer sees,
// working at once, and reviewing a report.
func TestPeerToolsSayWhatSideWorkNeeds(t *testing.T) {
	t.Parallel()
	model := &toolsSeen{}
	catalogueRun(t, model, scriptedSub)
	model.mu.Lock()
	defer model.mu.Unlock()
	for tool, wants := range map[string][]string{
		daxa2a.CreateTool: {
			"unless you name others in tools: read, write, edit, glob, grep, ls, bash",
			`only the tools that look: tools: ["read","glob","grep","ls","bash"]`,
			"It sees only what you send it",
			"Several agents may work at once; give them separate files",
			"Review what an agent reports before relying on it",
			"in the same response: the two run in that order",
		},
		// a2a-mcp's words; what a brief must hold is agent_create's and the guide's.
		daxa2a.AgentSendTool: {"new work, an answer to its question, or more for a task still working", "goes on as a task", "the agent sender is that one"},
	} {
		for _, want := range wants {
			if !strings.Contains(model.descs[tool], want) {
				t.Errorf("%s's description lacks %q: %s", tool, want, model.descs[tool])
			}
		}
	}
}
