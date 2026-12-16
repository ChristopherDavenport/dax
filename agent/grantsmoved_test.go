package agent

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
)

// A name means another server now when the record does not show it for that
// server, offered or configured.
func TestMovedNames(t *testing.T) {
	offered := func(from, name, final string) offeredName { return offeredName{offeredKey{from, name}, final} }
	config := []MCPServer{{Name: "gh"}, {Name: "mine"}}
	was := []ServersBeside{{Name: "s", Servers: []string{"gh"}}}
	for _, c := range []struct {
		name     string
		recorded map[offeredKey]string
		was      []ServersBeside
		names    []offeredName
		config   []MCPServer
		want     []string
	}{
		{name: "nothing offered", config: config},
		{name: "as recorded", recorded: map[offeredKey]string{{"", "p"}: "p", {"s", "p"}: "p-s"}, names: []offeredName{offered("", "p", "p"), offered("s", "p", "p-s")}, config: config},
		{name: "a server not recorded", recorded: map[offeredKey]string{{"", "p"}: "p"}, names: []offeredName{offered("", "p", "p"), offered("", "q", "q")}, want: []string{"q"}},
		{name: "the same name from another origin", recorded: map[offeredKey]string{{"", "p"}: "p"}, names: []offeredName{offered("s", "p", "p")}, want: []string{"p"}},
		{name: "a configured server's name, offered now", names: []offeredName{offered("s", "gh", "gh")}, want: []string{"gh"}},
		{name: "an offered server's name, configured now", recorded: map[offeredKey]string{{"", "gh"}: "gh"}, config: config, want: []string{"gh"}},
		{name: "a record with no map: what it offers now", names: []offeredName{offered("", "p", "p")}, want: []string{"p"}},
		{name: "a record with no map: a servers workspace's, configured now", was: was, config: config, want: []string{"gh"}},
		{name: "a record with a map says who had a name", recorded: map[offeredKey]string{{"", "p"}: "p"}, was: was, config: config},
	} {
		if got := movedNames(c.recorded, c.was, c.names, c.config); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A grant of the session comes back on a resume only while its server's name
// means the server it did, and one held back stays held on the resumes after.
func TestAGrantDoesNotMoveToAnotherServer(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	mine := []MCPServer{{Name: "p", Command: os.Args[0], Host: true}}
	for _, c := range []struct {
		name string
		// first and then set where p comes from at the start and on the
		// resumes; moved says the second is another server.
		first, then string
		moved       bool
	}{
		{"an offered server, resumed unchanged", "offered", "offered", false},
		{"your own server, resumed unchanged", "yours", "yours", false},
		{"your own server's name, offered now", "yours", "offered", true},
		{"an offered server's name, your own now", "offered", "yours", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			sw := serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
			// Each prompt calls p's ping once.
			model := &scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}}
			o := options(t, model)
			o.Policy = confirmPolicy(t)
			o.TrustMCP = true
			from := func(where string) {
				o.MCP, o.ServersWorkspace = nil, nil
				if where == "yours" {
					o.MCP = mine
				} else {
					o.ServersWorkspace = sw
				}
			}
			// run calls p's ping in s, answering an ask with grant, and
			// returns what was asked about.
			run := func(s *Session, grant GrantKind) []string {
				t.Helper()
				var asked, offered []string
				if _, err := Drive(t.Context(), s, grantPermit(s, grant, &asked, &offered), openresponses.UserText("go")); err != nil {
					t.Fatal(err)
				}
				return asked
			}
			from(c.first)
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if asked := run(s, GrantSession); len(asked) != 1 {
				t.Fatalf("the first call: asked %v", asked)
			}
			id := s.ID()
			s.Close()

			from(c.then)
			for i, want := range []bool{c.moved, c.moved} {
				warned.Reset()
				r, err := Resume(t.Context(), o, id)
				if err != nil {
					t.Fatal(err)
				}
				// Asked once when held back, and answered for this
				// call alone, so nothing new is granted.
				asked := run(r, GrantOnce)
				if (len(asked) == 1) != want {
					t.Errorf("resume %d: asked %v, want an ask: %v", i+1, asked, want)
				}
				said := warned.String()
				if got := strings.Contains(said, "not granted again for the session"); got != (c.moved && i == 0) {
					t.Errorf("resume %d said %q", i+1, said)
				}
				r.Close()
			}
		})
	}
}
