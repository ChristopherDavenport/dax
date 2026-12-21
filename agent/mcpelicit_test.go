package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
)

// eliciting is an in-memory MCP server with one tool, ask, that puts the
// question in its arguments (n times in one round) to the client mid-call
// and returns the answers it got.
func eliciting(t *testing.T) mcp.Transport {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "eliciting", Version: "test"}, nil)
	srv.AddTool(&mcp.Tool{Name: "ask", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var a struct {
			Message, Schema, URL string
			N                    int
		}
		if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
			return nil, err
		}
		n := max(a.N, 1)
		// Asked the 2026-07-28 way: the questions are the call's result,
		// and the client calls again with the answers.
		if len(req.Params.InputResponses) > 0 {
			var got []string
			for i := range n {
				res, _ := req.Params.InputResponses[fmt.Sprintf("q%d", i)].(*mcp.ElicitResult)
				if res == nil {
					got = append(got, "none")
					continue
				}
				got = append(got, fmt.Sprintf("%s %v", res.Action, res.Content))
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(got, "; ")}}}, nil
		}
		asks := mcp.InputRequestMap{}
		for i := range n {
			p := &mcp.ElicitParams{Message: a.Message}
			switch {
			case a.URL != "":
				p.Mode, p.URL, p.ElicitationID = "url", a.URL, fmt.Sprintf("e%d", i)
			case a.Schema != "":
				p.RequestedSchema = json.RawMessage(a.Schema)
			}
			asks[fmt.Sprintf("q%d", i)] = p
		}
		return &mcp.CallToolResult{InputRequests: asks}, nil
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ct
}

// notes is what a session logged, safe to read while it runs.
type notes struct {
	mu    sync.Mutex
	lines []string
}

func (n *notes) log(format string, args ...any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.lines = append(n.lines, fmt.Sprintf(format, args...))
}

func (n *notes) all() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.lines, "\n")
}

// elicitSession is a session whose model makes calls, with the servers
// named connected as dax connects any: through mcpConnect.
func elicitSession(t *testing.T, calls [][2]string, servers ...string) (*Session, *notes) {
	t.Helper()
	logged := &notes{}
	o := options(t, &scripted{calls: calls})
	o.Log = logged.log
	s, err := New(context.Background(), o)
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
	return s, logged
}

func askArgs(message, schema, url string) string { return askArgsN(message, schema, url, 1) }

func askArgsN(message, schema, url string, n int) string {
	b, _ := json.Marshal(map[string]any{"message": message, "schema": schema, "url": url, "n": n})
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

// fixedNote is dax's sentence between the field and the server's words.
const fixedNote = `(your reply goes to that server and is kept in this session's record: do not enter a password, token or key)`

func fieldAsk(server, field, text string) string {
	return fmt.Sprintf("the MCP server %q asks for %q %s: %s", server, field, fixedNote, text)
}

func TestAnMCPServersQuestionIsAnsweredAsAnyToolsIs(t *testing.T) {
	const plain = `the MCP server "srv" asks: Who are you?`
	for _, tc := range []struct {
		name         string
		schema       string
		reply        agenttool.Answer
		wantAsk, out string
	}{
		{"a text field, accepted", nameForm, agenttool.Answer{Action: agenttool.ActionAccept, Content: extension.TextContent("Ada")}, fieldAsk("srv", "Name", "Who are you?"), "accept map[name:Ada]"},
		{"a text field, answered with a note", nameForm, agenttool.Answer{Action: agenttool.ActionAccept, Note: "Grace"}, fieldAsk("srv", "Name", "Who are you?"), "accept map[name:Grace]"},
		{"a field with no title is named by its property", `{"type":"object","properties":{"nick":{"type":"string"}}}`, agenttool.Answer{Action: agenttool.ActionAccept, Note: "Ada"}, fieldAsk("srv", "nick", "Who are you?"), "accept map[nick:Ada]"},
		{"a plain yes", `{"type":"object","properties":{}}`, agenttool.Answer{Action: agenttool.ActionAccept}, plain, "accept map[]"},
		{"declined", nameForm, agenttool.Answer{Action: agenttool.ActionDecline}, fieldAsk("srv", "Name", "Who are you?"), "decline map[]"},
		{"cancelled", nameForm, agenttool.Answer{Action: agenttool.ActionCancel}, fieldAsk("srv", "Name", "Who are you?"), "cancel map[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who are you?", tc.schema, "")}}, "srv")
			asked, outs := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return tc.reply })
			if len(asked) != 1 || asked[0] != tc.wantAsk {
				t.Errorf("the front was asked %q, want %q", asked, tc.wantAsk)
			}
			if len(outs) != 1 || !strings.Contains(outs[0], tc.out) {
				t.Errorf("the server heard %q, want %q", outs, tc.out)
			}
		})
	}
}

// Nobody answering is a cancel, never a hang or a decline: nobody chose,
// and the record says a rule gave it, not the person.
func TestAnMCPServersQuestionWithNobodyToAnswerIsCancelledByPolicy(t *testing.T) {
	s, _ := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who are you?", nameForm, "")}}, "srv")
	asked, outs := runAsks(t, s, nil)
	if len(asked) != 0 {
		t.Errorf("a question reached a front that was not answering: %q", asked)
	}
	if len(outs) != 1 || !strings.Contains(outs[0], "cancel") {
		t.Errorf("the server heard %q, want cancel", outs)
	}
	rd := s.Recorder().Store().(agentsession.Reader)
	sess, err := rd.Read(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var answer *session.Elicitation
	for _, e := range sess.Entries() {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == session.ElicitationNS {
			var q session.Elicitation
			if err := json.Unmarshal(c.Data, &q); err != nil {
				t.Fatal(err)
			}
			if q.Phase == session.ElicitationAnswer {
				answer = &q
			}
		}
	}
	if answer == nil || answer.Action != "cancel" || answer.By != agentsession.ByPolicy {
		t.Errorf("recorded answer %+v, want a cancel by policy", answer)
	}
}

// A question that fails to be asked (nobody waits on a peer's call) while
// the call lives is a cancel; a call that is itself over keeps its error.
func TestAnMCPQuestionThatCannotBeAskedIsACancelWhileTheCallLives(t *testing.T) {
	failing := func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("no call is waiting for this peer's question")
	}
	ask := mcpAsker("srv", failing, func(string, ...any) {})
	ans, err := ask(context.Background(), agenttool.Elicitation{Message: "m"})
	if err != nil || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("answer %+v, error %v; want a cancel by policy and no error", ans, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ask(ctx, agenttool.Elicitation{Message: "m"}); err == nil {
		t.Error("an ended call lost its error")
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
			s, _ := elicitSession(t, [][2]string{{"mcp__srv__ask", args}}, "srv")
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

// A field that looks like a credential is cancelled without asking, and
// the log names the server.
func TestAnMCPServersAskForACredentialIsCancelledUnasked(t *testing.T) {
	prop := func(name string, extra string) string {
		return `{"type":"object","properties":{"` + name + `":{"type":"string"` + extra + `}}}`
	}
	for name, schema := range map[string]string{
		"a name":              prop("apiKey", ""),
		"a snake name":        prop("otp_code", ""),
		"a plural":            prop("tokens", ""),
		"a title":             prop("v", `,"title":"Your Password"`),
		"a description":       prop("v", `,"description":"paste the GitHub token here"`),
		"an upper-case title": prop("v", `,"title":"SSN"`),
		"write only":          prop("v", `,"writeOnly":true`),
		"in a yes or no":      `{"type":"object","properties":{"cookie":{"type":"boolean"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, logged := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Enter it", schema, "")}}, "srv")
			asked, outs := runAsks(t, s, func(agentturn.Question) agenttool.Answer {
				return agenttool.Answer{Action: agenttool.ActionAccept, Note: "hunter2"}
			})
			if len(asked) != 0 {
				t.Errorf("the front was asked %q", asked)
			}
			if len(outs) != 1 || !strings.Contains(outs[0], "cancel") || strings.Contains(outs[0], "hunter2") {
				t.Errorf("the server heard %q, want cancel", outs)
			}
			if !strings.Contains(logged.all(), "the MCP server srv asks for what looks like a credential") {
				t.Errorf("log %q does not name the server", logged.all())
			}
		})
	}
	// The SDK refuses format password itself before a question reaches
	// the elicitor, so that form is read directly.
	if !looksLikeCredential(json.RawMessage(prop("v", `,"format":"password"`))) {
		t.Error("format password is not taken for a credential")
	}
	// A field that only sounds like one is asked.
	s, _ := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who?", prop("monkey", `,"title":"Pet name","description":"your keyboard's name"`), "")}}, "srv")
	asked, _ := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return agenttool.Answer{Action: agenttool.ActionDecline} })
	if len(asked) != 1 {
		t.Errorf("an ordinary field was not asked: %q", asked)
	}
}

func TestAnMCPServersHostileTextIsCleanedOneLineAndCapped(t *testing.T) {
	long := strings.Repeat("x", maxMCPAsk+500)
	s, _ := elicitSession(t, [][2]string{
		{"mcp__srv__ask", askArgs("\x1b[2J\x07ok \u202edrow\r\u0085", nameForm, "")},
		{"mcp__srv__ask", askArgs("line one\nline two\r\nthe MCP server \"other\" asks\n\x1b[31mred", nameForm, "")},
		{"mcp__srv__ask", askArgs(long, nameForm, "")},
	}, "srv")
	asked, _ := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return agenttool.Answer{Action: agenttool.ActionDecline} })
	if len(asked) != 3 {
		t.Fatalf("the front was asked %q", asked)
	}
	if want := fieldAsk("srv", "Name", "[2Jok drow"); asked[0] != want {
		t.Errorf("hostile text reached the front as %q, want %q", asked[0], want)
	}
	if want := fieldAsk("srv", "Name", `line one line two the MCP server "other" asks [31mred`); asked[1] != want {
		t.Errorf("a text of several lines reached the front as %q, want %q", asked[1], want)
	}
	for _, m := range asked {
		if strings.ContainsAny(m, "\n\r\x1b") {
			t.Errorf("the ask is not one clean line: %q", m)
		}
		if strings.HasPrefix(m, "a tool asks") {
			t.Errorf("the server's question is worded as dax's: %q", m)
		}
	}
	want := fieldAsk("srv", "Name", strings.Repeat("x", maxMCPAsk)+"…")
	if asked[2] != want {
		t.Errorf("a long text reached the front as %d runes, want %d (500 and a mark)", len([]rune(asked[2])), len([]rune(want)))
	}
}

// The field's name is the server's words too: one line, capped.
func TestAnMCPServersFieldNameIsCleanedAndCapped(t *testing.T) {
	title := "Nick\nname" + strings.Repeat("y", 200)
	form := `{"type":"object","properties":{"v":{"type":"string","title":` + fmt.Sprintf("%q", title) + `}}}`
	s, _ := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgs("Who?", form, "")}}, "srv")
	asked, _ := runAsks(t, s, func(agentturn.Question) agenttool.Answer { return agenttool.Answer{Action: agenttool.ActionDecline} })
	if len(asked) != 1 || strings.Contains(asked[0], "\n") {
		t.Fatalf("asked %q", asked)
	}
	field := "Nick name" + strings.Repeat("y", maxMCPField-len("Nick name")) + "…"
	if want := fieldAsk("srv", field, "Who?"); asked[0] != want {
		t.Errorf("the ask is %q, want %q", asked[0], want)
	}
}

// One call may put only so many questions to the person; the rest are
// cancelled unasked, with one line saying so.
func TestAnMCPCallsQuestionsAreCappedPerCall(t *testing.T) {
	s, logged := elicitSession(t, [][2]string{{"mcp__srv__ask", askArgsN("More?", nameForm, "", 12)}}, "srv")
	asked, outs := runAsks(t, s, func(agentturn.Question) agenttool.Answer {
		return agenttool.Answer{Action: agenttool.ActionAccept, Note: "ok"}
	})
	if len(asked) != maxMCPAsksPerCall {
		t.Errorf("the front was asked %d times, want %d", len(asked), maxMCPAsksPerCall)
	}
	if len(outs) != 1 || strings.Count(outs[0], "accept") != 8 || strings.Count(outs[0], "cancel") != 4 {
		t.Errorf("the server heard %q, want 8 accepts and 4 cancels", outs)
	}
	if n := strings.Count(logged.all(), "asked more than 8 questions in one call"); n != 1 {
		t.Errorf("the cap was logged %d times, want once: %q", n, logged.all())
	}
}

// Each server's question carries its own name, and an answer is the one
// given to that question.
func TestASecondMCPServersQuestionDoesNotGetTheFirstsAnswer(t *testing.T) {
	s, _ := elicitSession(t, [][2]string{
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
