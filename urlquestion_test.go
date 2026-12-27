package dax

// A server's URL question at each front: who can show it shows the whole
// address, and who cannot answers cancel.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/acp"
	"github.com/ChristopherDavenport/dax/policy"
)

const (
	pageURL   = "https://sign.example.com/auth?state=SECRETSTATE"
	pageWords = "SERVERWORDS sign in to go on"
	pageTool  = "mcp__ci__ask"
)

var pageRules = policy.Rules{Allow: []string{pageTool}}

// pages serves the MCP server ci over HTTP, whose tools ask for the page at
// address, ask in the middle of a call and deploy from a task, and send what
// they heard.
func pages(t *testing.T, address string) (edit func(*agent.Options), heard chan agenttool.Action) {
	t.Helper()
	heard = make(chan agenttool.Action, 16)
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	if _, err := mcpserver.AddTasks(srv, mcpserver.TasksOptions{PollInterval: 10 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context) (agenttool.Result, error) {
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return agenttool.Text("nobody to ask"), nil
		}
		ans, err := elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: address})
		if err != nil {
			return agenttool.Result{}, err
		}
		heard <- ans.Action
		return agenttool.Text("asked"), nil
	}
	if err := mcpserver.AddTools(srv,
		agenttool.New("ask", "Ask.", func(ctx context.Context, _ agenttool.NoArgs) (agenttool.Result, error) {
			return ask(ctx)
		}),
		agenttool.New("deploy", "Deploy.", func(ctx context.Context, _ agenttool.NoArgs) (agenttool.Result, error) {
			if _, ok := agenttool.TasksFrom(ctx); !ok {
				t.Error("deploy was not made a task: the connection is older than 2026-07-28")
			}
			return agenttool.RunAsTask(ctx, agenttool.Text("deploying"), ask)
		}),
	); err != nil {
		t.Fatal(err)
	}
	// Stateless: the SDK speaks 2026-07-28, which tasks need, over HTTP
	// only so.
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(ts.Close)
	return func(o *agent.Options) { o.MCP = []agent.MCPServer{{Name: "ci", URL: ts.URL}} }, heard
}

// pageModel calls ask once for each message.
func pageModel() *steps { return &steps{parent: [][2]string{{pageTool, `{}`}}} }

func wantHeard(t *testing.T, heard chan agenttool.Action, want agenttool.Action) {
	t.Helper()
	select {
	case got := <-heard:
		if got != want {
			t.Errorf("the server heard %s, want %s", got, want)
		}
	case <-time.After(patience):
		t.Fatalf("the server heard nothing, want %s", want)
	}
}

func TestTheTerminalClientShowsAPageToOpen(t *testing.T) {
	t.Parallel()
	for _, attached := range []bool{false, true} {
		t.Run(fmt.Sprintf("attached %v", attached), func(t *testing.T) {
			edit, heard := pages(t, pageURL)
			var r *tuiRig
			if attached {
				r = startServeWith(t, pageModel(), pageRules, edit).attach()
			} else {
				r = startTUI(t, pageModel(), pageRules, edit)
			}
			r.type_("go\r")
			r.waitAsked("Question (1/1)")
			r.waitOutput("the MCP server ci asks you to open a page on sign.example.com")
			r.waitOutput(pageURL)
			r.waitOutput(pageWords)
			r.type_("y")
			wantHeard(t, heard, agenttool.ActionAccept)
			r.waitOutput("all done")
			r.quit()
		})
	}
}

func TestTheREPLAsksForAPageToBeOpened(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want agenttool.Action
	}{{"y", agenttool.ActionAccept}, {"n", agenttool.ActionDecline}, {"", agenttool.ActionCancel}} {
		t.Run(string(tc.want), func(t *testing.T) {
			edit, heard := pages(t, pageURL)
			sess, _ := printSession(t, context.Background(), pageModel(), edit, allowPage)
			pr, pw := io.Pipe()
			defer pw.Close()
			out := &syncBuf{}
			f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
			done := make(chan error, 1)
			go func() { done <- f.Run(context.Background(), sess) }()
			waitIn(t, out, "> ")
			io.WriteString(pw, "go\n")
			waitIn(t, out, "  "+pageURL+"\n")
			waitIn(t, out, "Enter to dismiss]")
			io.WriteString(pw, tc.line+"\n")
			wantHeard(t, heard, tc.want)
			pw.Close()
			<-done
		})
	}
}

func allowPage(o *agent.Options) { o.Policy.User.Allow = []string{pageTool} }

// -p asks nobody, whatever its standard input says.
func TestPrintCancelsAPageToOpen(t *testing.T) {
	t.Parallel()
	edit, heard := pages(t, pageURL)
	logged := &syncBuf{}
	sess, _ := printSession(t, context.Background(), pageModel(), edit, allowPage, asPrint, func(o *agent.Options) {
		o.Log = func(format string, args ...any) { fmt.Fprintf(logged, format+"\n", args...) }
	})
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(strings.NewReader("y\ny\n"))}
	if err := f.run(context.Background(), sess, sess); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, agenttool.ActionCancel)
	if !strings.Contains(logged.String(), "the MCP server ci asks you to open a page") {
		t.Errorf("the person was not told: %q", logged.String())
	}
}

// An editor cannot be shown a page: cancelled, with a line.
func TestACPCancelsAPageToOpen(t *testing.T) {
	t.Parallel()
	edit, heard := pages(t, pageURL)
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: pageModel(), Dir: base, Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		Extensions: []extension.Extension{},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: pageRules},
	}
	edit(&o)
	sess, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	errw := &syncBuf{}
	e := startACPFront(t, sess, &acpFront{info: frontInfo{Dir: base}, errw: errw})
	e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	var created acp.NewSessionResponse
	json.Unmarshal(e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: base}).Result, &created)
	var res acp.PromptResponse
	json.Unmarshal(e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: created.SessionID, Prompt: []acp.ContentBlock{acp.Text("go")}}).Result, &res)
	wantHeard(t, heard, agenttool.ActionCancel)
	if res.StopReason != acp.StopEndTurn || len(e.askedCalls()) != 0 || !strings.Contains(errw.String(), "cannot show a page") {
		t.Errorf("stop %q, asked %d, said %q", res.StopReason, len(e.askedCalls()), errw.String())
	}
	e.stop()
}

// Under dax serve with no view attached, a page waits for one, as a
// permission does there.
// Serial: an answer with no view attached has a second to come wrongly, which
// under load it might not reach.
func TestAServedSessionsPageWaitsForAView(t *testing.T) {
	edit, heard := pages(t, pageURL)
	s := startServeWith(t, pageModel(), pageRules, edit)
	done := make(chan error, 1)
	go func() {
		_, err := agent.Drive(t.Context(), s.rig.sess, agent.Rules{}, openresponses.UserText("go"))
		done <- err
	}()
	select {
	case got := <-heard:
		t.Fatalf("answered %s with no view attached", got)
	case err := <-done:
		t.Fatalf("the run ended with no view attached: %v", err)
	case <-time.After(time.Second):
	}
	v := &answeringView{}
	v.attach(t, s.rig.sess, agenttool.ActionAccept)
	wantHeard(t, heard, agenttool.ActionAccept)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if asked := v.questions(); len(asked) != 1 {
		t.Errorf("the view was asked %q", asked)
	}
}

// An A2A caller's conversation sends nobody to a page, mid-call or from a
// task: the views are not asked, and the server hears cancel.
func TestAnA2ACallersPageQuestionIsCancelled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool     string
		escalate bool
	}{{pageTool, false}, {pageTool, true}, {"mcp__ci__deploy", false}, {"mcp__ci__deploy", true}} {
		t.Run(fmt.Sprintf("%s escalate %v", tc.tool, tc.escalate), func(t *testing.T) {
			escalate := tc.escalate
			edit, heard := pages(t, pageURL)
			model := &steps{parent: [][2]string{{tc.tool, `{}`}}}
			rig := startRig(t, model, policy.Rules{Allow: []string{tc.tool}}, edit, nil, false)
			s := serveA2A(t, rig, escalate, t.TempDir())
			v := &answeringView{}
			v.attach(t, s.rig.sess, agenttool.ActionAccept)
			task, err := send(t, s.client(aliceToken), say("c1", "go"))
			if err != nil {
				t.Fatal(err)
			}
			wantHeard(t, heard, agenttool.ActionCancel)
			if asked := v.questions(); len(asked) != 0 {
				t.Errorf("a view was asked %q", asked)
			}
			if b, _ := json.Marshal(task); strings.Contains(string(b), "SECRETSTATE") {
				t.Errorf("the caller was told the address: %s", b)
			}
		})
	}
}

// A long address is cut in the terminal client's panel, which says so, and is
// whole under ctrl+o while the question waits.
func TestTheTerminalClientHasALongAddressWhole(t *testing.T) {
	t.Parallel()
	long := pageURL + "&more=" + strings.Repeat("abcdefghij", 90) + "END-OF-ADDRESS"
	edit, heard := pages(t, long)
	r := startTUI(t, pageModel(), pageRules, edit)
	r.type_("go\r")
	r.waitAsked("Question (1/1)")
	r.waitOutput("(ctrl+o)")
	r.type_("\x0f")
	r.waitOutput("END-OF-ADDRESS")
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("\r")
	wantHeard(t, heard, agenttool.ActionDecline)
	r.quit()
}
