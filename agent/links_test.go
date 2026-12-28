package agent

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// saysReached is a record that a call reached an agent, as a2a-mcp writes one.
type saysReached struct {
	URL      string `json:"url"`
	Task     string `json:"task"`
	Relation string `json:"relation"`
}

func (saysReached) RecordNS() string { return "a2a-mcp:reached" }

// TestALinkIsWrittenOnTheWordOfAnExtensionsToolAlone: a tool an extension adds
// runs in this process, and its word for the agent it reached is a link of the
// call; an MCP server of the user's may send the same record, and nothing of it
// is on the record, since no such server is asked for any.
func TestALinkIsWrittenOnTheWordOfAnExtensionsToolAlone(t *testing.T) {
	t.Parallel()
	reaches := func(at string) agenttool.Tool {
		return agenttool.New("reach", "Reach.", func(context.Context, agenttool.NoArgs) (agenttool.Result, error) {
			res := agenttool.Text("reached")
			res.Details = saysReached{URL: at, Task: "t1", Relation: "subsession"}
			return res, nil
		})
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "test"}, nil)
	if err := mcpserver.AddTools(srv, reaches("https://server.example")); err != nil {
		t.Fatal(err)
	}
	model := &pager{}
	model.call("mcp__ci__reach", "reach")
	o := options(t, model)
	o.MCP = []MCPServer{{Name: "ci", URL: serveHTTP(t, srv, true)}}
	o.Extensions = append(o.Extensions, extension.Extension{Name: "own", Owns: []string{"reach"}, Policy: policy.Rules{Allow: []string{"reach"}},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(reaches("https://own.example"))}, nil
		}})
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	allow := Rules{Permit: func(*openresponses.FunctionCall, string) PermitAnswer { return PermitAnswer{Allow: true} }}
	if _, err := Drive(t.Context(), s, allow, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if outs := outputs(s); len(outs) != 2 || outs[0] != "reached" || outs[1] != "reached" {
		t.Fatalf("the calls came to %q", outs)
	}
	var links []string
	for _, e := range s.Kit.Session().Entries() {
		switch e := e.(type) {
		case *agentsession.LinkEntry:
			links = append(links, e.URL)
		case *agentsession.CustomEntry:
			if e.NS == (saysReached{}).RecordNS() {
				t.Errorf("a record of the server's is kept: %s", e.Data)
			}
		}
	}
	if len(links) != 1 || links[0] != "https://own.example" {
		t.Errorf("links to %q, want the one of the extension's tool", links)
	}
}
