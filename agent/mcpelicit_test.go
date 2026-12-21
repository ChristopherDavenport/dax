package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
)

// eliciting is an in-memory MCP server with one tool, ask, that puts the
// question in its arguments to the client mid-call and returns the
// answer it got.
func eliciting(t *testing.T) mcp.Transport {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "eliciting", Version: "test"}, nil)
	srv.AddTool(&mcp.Tool{Name: "ask", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Asked the 2026-07-28 way: the question is the call's result,
		// and the client calls again with the answer.
		if res, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult); ok {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s %v", res.Action, res.Content)}}}, nil
		}
		var a struct{ Message, Schema, URL string }
		if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
			return nil, err
		}
		p := &mcp.ElicitParams{Message: a.Message}
		switch {
		case a.URL != "":
			p.Mode, p.URL, p.ElicitationID = "url", a.URL, "e1"
		case a.Schema != "":
			p.RequestedSchema = json.RawMessage(a.Schema)
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"q": p}}, nil
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ct
}

// elicitSession is a session whose model makes calls, with the servers
// named connected as dax connects any: through mcpConnect.
func elicitSession(t *testing.T, calls [][2]string, servers ...string) *Session {
	t.Helper()
	s, err := New(context.Background(), options(t, &scripted{calls: calls}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, name := range servers {
		ct := eliciting(t)
		var used bool
		dial := mcpDial(func(context.Context) (mcp.Transport, error) {
			if used {
				return nil, fmt.Errorf("one start only")
			}
			used = true
			return ct, nil
		})
		tr, opts, err := s.mcpConnect(context.Background(), name, dial, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Kit.AddMCPTransport(context.Background(), tr, opts...); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func askArgs(message, schema, url string) string {
	b, _ := json.Marshal(map[string]string{"message": message, "schema": schema, "url": url})
	return string(b)
}

// runAsks drives s with every call allowed and each question answered by
// reply (nil: nobody answers), and returns the questions as the front
// was asked and the outputs.
func runAsks(t *testing.T, s *Session, reply func(agentturn.Question) agenttool.Answer) (asked []string, outs []string) {
	t.Helper()
	var mu sync.Mutex
	rules := Rules{Permit: func(*openresponses.FunctionCall, string) PermitAnswer { return PermitAnswer{Allow: true} }}
	if reply != nil {
		rules.Reply = func(q agentturn.Question) agenttool.Answer {
			mu.Lock()
			asked = append(asked, q.Elicitation.Message)
			mu.Unlock()
			return reply(q)
		}
	}
	if _, err := Drive(context.Background(), s, rules, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return asked, outputs(s)
}

const nameForm = `{"type":"object","properties":{"name":{"type":"string","title":"Name"}},"required":["name"]}`

func TestAnMCPServersQuestionIsAnsweredAsAnyToolsIs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema string
		reply  agenttool.Answer
		want   string
	}{
		{"a text field, accepted", nameForm, agenttool.Answer{Action: agenttool.ActionAccept, Content: extension.TextContent("Ada")}, "accept map[name:Ada]"},
		{"a text field, answered with a note", nameForm, agenttool.Answer{Action: agenttool.ActionAccept, Note: "Grace"}, "accept map[name:Grace]"},
		{"a plain yes", `{"type":"object","properties":{}}`, agenttool.Answer{Action: agenttool.ActionAccept}, "accept map[]"},
		{"declined", nameForm, agenttool.Answer{Action: agenttool.ActionDecline}, "decline map[]"},
		{"cancelled", nameForm, agenttool.Answer{Action: agenttool.ActionCancel}, "cancel map[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who are you?", tc.schema, "")}}, "srv")
			asked, outs := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return tc.reply })
			if len(asked) != 1 || asked[0] != `the MCP server "srv" asks: Who are you?` {
				t.Errorf("the front was asked %q", asked)
			}
			if len(outs) != 1 || !strings.Contains(outs[0], tc.want) {
				t.Errorf("the server heard %q, want %q", outs, tc.want)
			}
		})
	}
}

// Nobody answering is a cancel, never a hang or a decline: nobody chose.
func TestAnMCPServersQuestionWithNobodyToAnswerIsCancelled(t *testing.T) {
	s := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who are you?", nameForm, "")}}, "srv")
	asked, outs := runAsks(t, s, nil)
	if len(asked) != 0 {
		t.Errorf("a question reached a front that was not answering: %q", asked)
	}
	if len(outs) != 1 || !strings.Contains(outs[0], "cancel") {
		t.Errorf("the server heard %q, want cancel", outs)
	}
}

// What dax's fronts cannot show is cancelled as for any tool: a form of
// more than a plain text field, and a page to visit.
func TestAnMCPServersFormOrPageTheFrontsCannotShowIsCancelled(t *testing.T) {
	for name, args := range map[string]string{
		"an enum":    askArgs("Colour?", `{"type":"object","properties":{"c":{"type":"string","enum":["red","blue"]}}}`, ""),
		"two fields": askArgs("Who?", `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}}}`, ""),
		"a page":     askArgs("Log in", "", "https://example.com/login"),
	} {
		t.Run(name, func(t *testing.T) {
			s := elicitSession(t, [][2]string{{"mcp__srv__ask", args}}, "srv")
			asked, outs := runAsks(t, s, func(agentturn.Question) agenttool.Answer {
				return agenttool.Answer{Action: agenttool.ActionAccept}
			})
			if len(asked) != 0 {
				t.Errorf("the front was asked %q", asked)
			}
			if len(outs) != 1 || !strings.Contains(outs[0], "cancel") {
				t.Errorf("the server heard %q, want cancel", outs)
			}
		})
	}
}

func TestAnMCPServersHostileTextIsCleanedAndItsOwn(t *testing.T) {
	long := strings.Repeat("x", maxMCPAsk+500)
	s := elicitSession(t, [][2]string{
		{"mcp__srv__ask", askArgs("\x1b[2J\x07ok \u202edrow\r\u0085", nameForm, "")},
		{"mcp__srv__ask", askArgs(long, nameForm, "")},
	}, "srv")
	asked, _ := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return agenttool.Answer{Action: agenttool.ActionDecline} })
	if len(asked) != 2 {
		t.Fatalf("the front was asked %q", asked)
	}
	if want := `the MCP server "srv" asks: [2Jok drow`; asked[0] != want {
		t.Errorf("hostile text reached the front as %q, want %q", asked[0], want)
	}
	if n := len([]rune(asked[1])); n > len([]rune(`the MCP server "srv" asks: `))+maxMCPAsk+1 {
		t.Errorf("long text reached the front at %d runes", n)
	}
	for _, m := range asked {
		if strings.HasPrefix(m, "a tool asks") {
			t.Errorf("the server's question is worded as dax's: %q", m)
		}
	}
}

// Each server's question carries its own name, and an answer is the one
// given to that question.
func TestASecondMCPServersQuestionDoesNotGetTheFirstsAnswer(t *testing.T) {
	s := elicitSession(t, [][2]string{
		{"mcp__one__ask", askArgs("Name?", nameForm, "")},
		{"mcp__two__ask", askArgs("Name?", nameForm, "")},
	}, "one", "two")
	asked, outs := runAsks(t, s, func(q agentturn.Question) agenttool.Answer {
		who := "nobody"
		switch {
		case strings.Contains(q.Elicitation.Message, `"one"`):
			who = "first"
		case strings.Contains(q.Elicitation.Message, `"two"`):
			who = "second"
		}
		return agenttool.Answer{Action: agenttool.ActionAccept, Content: extension.TextContent(who)}
	})
	if len(asked) != 2 || len(outs) != 2 {
		t.Fatalf("asked %q, outputs %q", asked, outs)
	}
	if !strings.Contains(outs[0], "map[name:first]") || !strings.Contains(outs[1], "map[name:second]") {
		t.Errorf("answers %q", outs)
	}
}
