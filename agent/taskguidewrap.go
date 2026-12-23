package agent

import (
	"context"
	"strconv"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// withTaskGuide wraps t so that a call whose work goes on as a task
// tells the model so (agenttool RFC 0002, What the model is told). The
// harness says it, not each producer: an MCP server's immediate result
// is the server's own text, as "slow_compute is under way", with no task
// id, and a model given none looks for the task with the task tools.
// A result that hands back a task and does not already name its id gets
// taskguide.Started's guidance appended, after any text or parts it
// has. Any other result, and an error, pass as they are. A nil t is nil.
func withTaskGuide(t agenttool.Tool) agenttool.Tool {
	if t == nil {
		return nil
	}
	what := "The work of " + t.Name()
	return agenttool.Wrap(t, func(ctx context.Context, c agenttool.Call) (agenttool.Result, error) {
		res, err := t.Execute(ctx, c)
		if err != nil || res.Task == nil {
			return res, err
		}
		// The ID may be a remote server's, and a text of agentturn's
		// names it quoted.
		id := res.Task.ID()
		if text := outputText(res.Output); strings.Contains(text, id) || strings.Contains(text, strconv.Quote(id)) {
			return res, nil
		}
		guide := taskguide.Started(what, foreign.ID(id))
		switch {
		case len(res.Output.Parts) > 0:
			res.Output.Parts = append(res.Output.Parts, &openresponses.InputText{Text: guide})
		case res.Output.Text != "":
			res.Output.Text += "\n" + guide
		default:
			res.Output.Text = guide
		}
		return res, nil
	})
}

// outputText is every text of an output, its text and its text parts,
// for finding a task id in it.
func outputText(o openresponses.FunctionCallOutputData) string {
	var b strings.Builder
	b.WriteString(o.Text)
	for _, p := range o.Parts {
		if t, ok := p.(*openresponses.InputText); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
