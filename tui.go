package dax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/dax/toolrender"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/tool"
)

// tuiFront is the terminal client, agentconsole: a view of the
// session's record and its events, which sends what the user asks to
// the session as intents (client.Direct over the session, dax's
// controller: its rules, the kit's engine, the recorder). It holds
// nothing it can act on. Everything that asks the user is answered on
// its screen, and nothing reads standard input once it has the
// terminal:
//
//   - A call the policy defers is a permission the client shows, y or n,
//     answered with Resume, which puts the answers through the kit's
//     engine. A call the engine only held beside it is not shown, since
//     the answers release it. The reason shown is the policy's, with
//     what it was asking about: the rule, the secret path, the git
//     config key, the part of a command line.
//   - A call a sub-agent (a peer's, say) makes that the policy asks
//     about is a question the client asks while the run goes, y, a for
//     yes with a note, or n with an optional reason, answered with
//     Reply: the sub-agent's run waits inside the main agent's call, so
//     it cannot be a permission, which a run that ended answers.
//   - A tool's request for information (MCP elicitation) is not asked:
//     the session cancels it (Session.elicit). An MCP server's question
//     and a peer's are results of the model's calls.
//   - A stamped call that changed since it was allowed returns an error
//     to the model, which shows in the transcript and which the model
//     answers by making the call again.
type tuiFront struct {
	info frontInfo
	// console are the options console.Run is given; tests add the pipe.
	console []console.Option
	// out is where the start lines and the notes after the run go.
	out io.Writer
	// pause waits for Enter after start lines that carry warnings or
	// omissions, which the alternate screen would otherwise hide. It is
	// set only when both standard input and output are terminals, since
	// the prompt goes to the output and the answer comes from the input.
	pause bool
	in    io.Reader
	// errOut is where held-back warnings go if the session cannot be
	// opened; nil is standard error.
	errOut io.Writer
	// run is console.Run; tests replace it.
	run func(context.Context, client.Record, client.Source, client.Controller, ...console.Option) error

	// warnings are what dax warns about (agent.CaptureWarnings), the
	// executor's launcher's standard error among them, held back from
	// Prepare until the client has given the screen up: those from
	// before it takes the screen are shown before, the rest after.
	warnings heldOutput

	mu      sync.Mutex
	log     []string
	restore func()
}

// heldOutput is output held back while the client has the screen,
// written to from any goroutine: the executor's launcher writes from
// its own. It keeps the last maxHeld bytes.
type heldOutput struct {
	mu      sync.Mutex
	b       []byte
	dropped bool
}

// maxHeld bounds what heldOutput keeps of a noisy launcher.
const maxHeld = 64 << 10

func (h *heldOutput) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.b = append(h.b, p...)
	if over := len(h.b) - maxHeld; over > 0 {
		h.b = h.b[over:]
		// Start at a line, not in the middle of one.
		if i := bytes.IndexByte(h.b, '\n'); i >= 0 {
			h.b = h.b[i+1:]
		}
		h.dropped = true
	}
	return len(p), nil
}

// take returns what is held, cleaned, and empties it.
func (h *heldOutput) take() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := view.Clean(string(h.b))
	if h.dropped {
		s = "[earlier output dropped]\n" + s
	}
	h.b, h.dropped = nil, false
	return s
}

// Prepare collects what the session would have printed, and holds back
// its warnings, while the client has the screen.
func (f *tuiFront) Prepare(o *agent.Options) {
	o.Log = func(format string, args ...any) {
		f.mu.Lock()
		f.log = append(f.log, fmt.Sprintf(format, args...))
		f.mu.Unlock()
	}
	f.restore = agent.CaptureWarnings(&f.warnings)
}

// executorBanner is the start line that says where the tools act when
// it is not here, in the terminal client and the REPL.
func executorBanner(executor string) string { return "executor: " + executor }

// elsewhereBanner is the start line that says where the tools act when
// it is not here: the executor's, or the served workspace's; "" when
// they act here.
func elsewhereBanner(info frontInfo) string {
	switch {
	case info.Executor != "":
		return executorBanner(info.Executor)
	case info.Workspace != "":
		return "workspace: " + info.Workspace
	}
	return ""
}

// elsewhereLines are the start lines every front prints, with or
// without -v, about what is not here: where the tools act
// (elsewhereBanner), and the servers workspace whose servers the
// session connects, so the user is told that tools come from another
// machine.
func elsewhereLines(info frontInfo) []string {
	var lines []string
	if l := elsewhereBanner(info); l != "" {
		lines = append(lines, l)
	}
	if info.Servers != "" {
		lines = append(lines, "servers: "+info.Servers)
	}
	return lines
}

// banner is the lines dax shows at start in every front.
func banner(info frontInfo, si agent.Info) []string {
	// The root is the workspace's to report, so it is cleaned as any
	// text from elsewhere is.
	lines := []string{fmt.Sprintf("%s · %s %s · %s", info.Name, info.Provider, info.Model, view.Clean(info.Dir))}
	if info.ModelInfo != "" {
		lines = append(lines, "model: "+info.ModelInfo)
	}
	lines = append(lines, elsewhereLines(info)...)
	if si.Recorded {
		lines = append(lines, sessionLine(si))
	}
	if info.Policy != "" {
		lines = append(lines, "policy: "+info.Policy)
	}
	return append(lines, assemblyLines(si)...)
}

func (f *tuiFront) Run(ctx context.Context, sess *agent.Session) error {
	si := sess.Info()
	out := f.out
	if out == nil {
		out = os.Stdout
	}
	// The start lines stay on the terminal under the client's alternate
	// screen, so they are printed only with -v, but for where the tools
	// act when that is not here: the executor's or the served
	// workspace's line, and the servers workspace's, are printed either
	// way. A warning is printed
	// either way, and waited on, since it may say the store was exposed.
	if f.info.Verbose {
		for _, l := range banner(f.info, si) {
			fmt.Fprintln(out, view.Clean(l))
		}
	} else {
		for _, l := range elsewhereLines(f.info) {
			// With the executor segment on the status line, where the
			// tools act is shown there, the whole session long.
			if f.info.Status.Shows("executor") && l == elsewhereBanner(f.info) {
				continue
			}
			fmt.Fprintln(out, view.Clean(l))
		}
	}
	// The warnings stay captured while the client has the screen, so
	// nothing draws over it: what comes meanwhile (the executor's
	// launcher's complaints) is printed when it exits.
	warn := f.warnings.take()
	if warn != "" {
		fmt.Fprint(out, warn)
	}
	// An AGENTS.md file left out for the budget is said either way: the
	// model was not given instructions the person may count on.
	notice := agentsMDNotice(si, f.info.UserConfig)
	if notice != "" {
		fmt.Fprintln(out, view.Clean(notice))
	}
	omitted := f.info.Verbose && len(si.Omitted) > 0
	if f.pause && (warn != "" || notice != "" || omitted) {
		// The client takes the whole screen, and what is above it goes
		// out of sight: wait until it has been read.
		fmt.Fprint(out, "press Enter to start the terminal client ")
		in := f.in
		if in == nil {
			in = os.Stdin
		}
		bufio.NewReader(in).ReadString('\n')
	}
	// What dax noted while the client had the screen (with -v), and how
	// to resume the session, are printed however the client ends, a panic
	// in it included.
	defer func() {
		r := recover()
		if f.restore != nil {
			f.restore()
			f.restore = nil
		}
		f.flush(out, sess.Info())
		if r != nil {
			panic(r)
		}
	}()
	// In a herdr pane, herdr is told the session's state, title and
	// how to resume it, from session to session, and the pane is
	// released when the client ends (before the lines above).
	hh := herdrFor(f.info.Herdr, f.info.Name, f.info.Args, f.info.Recording, sess)
	defer hh.Close()
	for {
		next, err := f.session(ctx, sess, hh)
		if next == nil {
			return err
		}
		f.info.moved(sess, next)
		hh.Move(next)
		sess = next
	}
}

// session runs the client over sess until the user leaves, or a
// command opens another session, which it returns. hh is the herdr
// host, nil outside a herdr pane.
func (f *tuiFront) session(ctx context.Context, sess *agent.Session, hh *herdrHost) (*agent.Session, error) {
	rec, err := client.RecordOf(sess.Recorder())
	if err != nil {
		return nil, err
	}
	// The client answers the questions asked while a call runs.
	defer sess.Answering()()
	opts := append([]console.Option{console.WithToolRenderers(withMCPRenderers(f.info.Renderers, sess.Tools())), console.WithToolSummarizers(f.info.Summarizers), console.WithChildLabel(childLabel)}, f.console...)
	if f.info.Origin != nil {
		opts = append(opts, console.WithToolOrigin(f.info.Origin))
	}
	if f.info.Colors != nil {
		opts = append(opts, console.WithPalette(f.info.Colors.Palette()))
	}
	if f.info.Cost != nil {
		opts = append(opts, console.WithCost(f.info.Cost))
	}
	if f.info.ShowReasoning {
		opts = append(opts, console.WithReasoningShown())
	}
	// The status line is the config's, else the client's default (the
	// zero line), with the provider's prompt-cache TTL for its cache
	// segment, and, in a herdr pane, a notice there when it expires.
	var redraw func()
	var line console.StatusLine
	if f.info.Status != nil {
		h := newStatus(f.info, sess)
		line = h.line()
		redraw = h.redraw
		if f.info.Status.Shows("git") || f.info.Status.Shows("mode") || f.info.Status.Shows("background") {
			sctx, stop := context.WithCancel(ctx)
			defer stop()
			go h.run(sctx)
		}
	}
	line.CacheTTL = liveCacheTTL(f.info)
	line.CacheExpired = cacheExpired(hh)
	opts = append(opts, console.WithStatus(line))
	// A running bash call shows its limit beside the time it has run,
	// and the terminal's title says which session this is and what it
	// does.
	opts = append(opts, console.WithCallTimeout(callTimeout), console.WithTitle(terminalTitle(f.info.Name, sess.Name)))
	// The panel offers "yes, always" where dax offers a grant (a for the
	// session, A kept for the project), and the grant is made before
	// the answers resume the run.
	opts = append(opts, console.WithGrantOffer(func(ctx context.Context, p view.Permission) client.GrantOffer {
		o := sess.GrantOffer(ctx, p.CallID)
		// A folder's pass is read as its sentence; its rule is what comes
		// back.
		return client.GrantOffer{Rule: o.Rule, Label: o.Words, Saved: o.Saved}
	}))
	// The same for the question a sub-agent's or made agent's call puts:
	// f beside y, for the session alone.
	asked := &questionOffers{g: sess}
	opts = append(opts, console.WithQuestionOffer(asked.offer))
	// A slash at the start of the input lists the commands, and @
	// completes the MCP servers' resources as mentions.
	opts = append(opts, console.WithCompletion(firstCompletion(commandCompletion(sess), mentionCompletion(sess))))
	act := withModes(withGrants(asked.granting(answeredBy(client.Direct(sess, client.WithAnswers(daxAnswer)), agent.AtTerminal)), sess), sess, redraw)
	// A command that opens a session (/new, /resume) ends this client,
	// and Run enters it again over the new one.
	cctx, leave := context.WithCancel(ctx)
	defer leave()
	sw := &switching{Session: sess, leave: leave}
	err = runConsole(cctx, f.run, rec, sess, act, sess, sw, opts)
	if n := sw.next.Load(); n != nil {
		return n, nil
	}
	return nil, err
}

// completion is the function the terminal client asks to complete the
// input's word (console.WithCompletion).
type completion = func(context.Context, console.Completing) []console.Completion

// firstCompletion asks each of fns in turn and gives the first list
// with anything in it.
func firstCompletion(fns ...completion) completion {
	return func(ctx context.Context, c console.Completing) []console.Completion {
		for _, fn := range fns {
			if out := fn(ctx, c); len(out) > 0 {
				return out
			}
		}
		return nil
	}
}

// commandCompletion completes a slash command's line as it is typed,
// from commandList. The first word, a slash that starts the input,
// lists the commands the word begins: dax's own, then the session's
// prompt templates, its skills and its MCP servers' prompts, where ctl
// offers them (dax attach offers none of them). So a lone slash shows every command.
// After one of dax's commands, the next word lists its subcommands and
// the values its argument takes (/mcp: add, remove; /think: on, off),
// and after a subcommand its values, those the session has among them
// (the sessions /resume takes, the servers /mcp remove does, the
// skills /skills approve does). Tab puts the chosen one in the
// input, with a space after it when more follows, and the client then
// asks about the word that space starts, so what follows is listed
// before any of it is typed. A line that starts with two slashes, and
// any line after the first, is the model's text and completes nothing.
// The servers' prompts are listed again at most every few seconds, as
// the resources are; a name or a help line that would carry a
// terminal's controls is left out or cleaned.
func commandCompletion(ctl agent.Controls) completion {
	var mu sync.Mutex
	var cached []agent.MCPPrompt
	var at time.Time
	prompts := func(ctx context.Context) []agent.MCPPrompt {
		mp, ok := ctl.(mcpPrompter)
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if at.IsZero() || time.Since(at) > resourcesFresh {
			mu.Unlock()
			list := mp.MCPPrompts(ctx)
			mu.Lock()
			cached, at = list, time.Now()
		}
		return cached
	}
	// A command's live values are read again at most every few
	// seconds too: the sessions are a listing of the store.
	type read struct {
		values []commandValue
		at     time.Time
	}
	var liveMu sync.Mutex
	reads := map[string]read{}
	live := func(ctx context.Context, s commandSpec) []commandValue {
		if s.live == nil {
			return nil
		}
		key := s.usage()
		liveMu.Lock()
		r, ok := reads[key]
		liveMu.Unlock()
		if ok && time.Since(r.at) <= resourcesFresh {
			return r.values
		}
		r = read{values: s.live(ctx, ctl), at: time.Now()}
		liveMu.Lock()
		reads[key] = r
		liveMu.Unlock()
		return r.values
	}
	return func(ctx context.Context, c console.Completing) []console.Completion {
		if !strings.HasPrefix(c.Before, "/") || strings.HasPrefix(c.Before, "//") || strings.Contains(c.Before, "\n") {
			return nil
		}
		var out []console.Completion
		seen := map[string]bool{}
		// add offers word when the typed word begins it, once; more is
		// whether something follows it on the line.
		add := func(word string, more bool, args, help string) {
			if seen[word] || !strings.HasPrefix(word, c.Word) || view.CleanLine(word) != word {
				return
			}
			seen[word] = true
			text := word
			if more {
				text += " "
			}
			out = append(out, console.Completion{Text: text, Help: strings.TrimSpace(args + "  " + oneLine(help, maxDescription))})
		}
		values := func(s commandSpec) {
			for _, v := range s.values {
				add(v, false, "", "")
			}
			word := strings.ToLower(c.Word)
			for _, v := range live(ctx, s) {
				// A value is offered by what it is also known by, too:
				// Tab puts its text in whichever the word was part of.
				if v.also != "" && word != "" && !strings.HasPrefix(v.text, c.Word) && strings.Contains(strings.ToLower(v.also), word) {
					if !seen[v.text] && view.CleanLine(v.text) == v.text {
						seen[v.text] = true
						out = append(out, console.Completion{Text: v.text, Help: oneLine(v.help, maxDescription)})
					}
					continue
				}
				add(v.text, false, "", v.help)
			}
		}
		prior := strings.Fields(strings.TrimSuffix(c.Before, c.Word))
		switch len(prior) {
		case 0:
			for _, s := range commandList {
				if s.slash() {
					add(s.name, commandTakes(s.name), strings.TrimSpace(s.sub+" "+s.args), s.help)
				}
			}
			if tp, ok := ctl.(templater); ok {
				for _, p := range tp.Templates() {
					help := "prompt template " + p.Path
					if p.Project {
						help += " (the project's)"
					}
					add("/"+p.Name, true, "[args]", help)
				}
			}
			for _, s := range skillCommands(ctl) {
				add("/"+s.Name, true, "[args]", "skill: "+s.Description)
			}
			for _, p := range prompts(ctx) {
				var args []string
				for _, a := range p.Arguments {
					args = append(args, "<"+oneLine(a, maxField)+">")
				}
				add("/"+p.Command, len(args) > 0, strings.Join(args, " "), p.Description)
			}
		case 1:
			for _, s := range commandList {
				if !s.slash() || s.name != prior[0] {
					continue
				}
				if s.sub == "" {
					values(s)
				} else {
					add(s.sub, s.args != "", s.args, s.help)
				}
			}
		case 2:
			for _, s := range commandList {
				if s.slash() && s.name == prior[0] && s.sub == prior[1] {
					values(s)
				}
			}
		}
		return out
	}
}

// commandTakes is whether anything follows name on a line: one of its
// forms has a subcommand or arguments.
func commandTakes(name string) bool {
	return slices.ContainsFunc(commandList, func(s commandSpec) bool {
		return s.name == name && (s.sub != "" || s.args != "")
	})
}

// mentionCompletion completes a word that starts with @ from the MCP
// servers' resources (agent.Session.MCPResources), listed again at most
// every few seconds, since the client asks at every keystroke. A
// mention or a help line that would carry a terminal's controls is
// left out or cleaned: both are a server's text.
func mentionCompletion(m mentioner) func(context.Context, console.Completing) []console.Completion {
	var mu sync.Mutex
	var cached []agent.MCPResource
	var at time.Time
	return func(ctx context.Context, c console.Completing) []console.Completion {
		if !strings.HasPrefix(c.Word, "@") {
			return nil
		}
		mu.Lock()
		if time.Since(at) > resourcesFresh {
			mu.Unlock()
			list := m.MCPResources(ctx)
			mu.Lock()
			cached, at = list, time.Now()
		}
		rs := cached
		mu.Unlock()
		var out []console.Completion
		for _, r := range rs {
			if !strings.HasPrefix(r.Mention, c.Word) || view.CleanLine(r.Mention) != r.Mention {
				continue
			}
			help := r.Name
			if r.Description != "" {
				help = strings.TrimSpace(help + "  " + r.Description)
			}
			out = append(out, console.Completion{Text: r.Mention, Help: oneLine(help, maxDescription)})
		}
		return out
	}
}

// resourcesFresh is how long a listing of the servers' resources
// completes mentions before it is asked again.
const resourcesFresh = 5 * time.Second

// switching is the session's controls with Reopen ending the client
// that runs over it, once the session it opened is there to move to.
type switching struct {
	*agent.Session
	leave func()
	next  atomic.Pointer[agent.Session]
}

// Reopen opens the session to move to (agent.Session.Reopen) and ends
// the client.
func (s *switching) Reopen(ctx context.Context, id string) (*agent.Session, error) {
	n, err := s.Session.Reopen(ctx, id)
	if err != nil {
		return nil, err
	}
	s.next.Store(n)
	s.leave()
	return n, nil
}

// withGrants is act with the grants the permission panel's answers ask
// for made first (client.Direct makes none): each approval with a grant
// of the session's or the project's, through the session's Grant,
// which refuses a rule it did not offer. A grant that fails leaves the
// approval for the call alone, said as a warning.
func withGrants(act client.Controller, ctl agent.Controls) client.Controller {
	g, ok := ctl.(granter)
	if !ok {
		return act
	}
	return func(ctx context.Context, in client.Intent) error {
		if a, ok := in.(client.Answer); ok {
			for _, c := range a.Calls {
				if c.Verdict != client.VerdictApprove || c.Grant == client.GrantOnce {
					continue
				}
				kind := agent.GrantSession
				if c.Grant == client.GrantSaved {
					kind = agent.GrantSaved
				}
				if err := g.Grant(ctx, c.CallID, kind, c.Rule); err != nil {
					fmt.Fprintf(agent.Warnings(), "dax: approved once: %v\n", err)
				}
			}
		}
		return act(ctx, in)
	}
}

// questionOffers are the grants the panel shows with questions about a
// call, and their making. A client.Reply names its question by ID alone,
// so what each was shown is kept.
type questionOffers struct {
	g     questionGranter
	mu    sync.Mutex
	shown map[string]shownOffer // by question ID
}

// maxShown bounds what is kept of questions that went away without the
// person's answer, which nothing here is told of. Past it all is forgotten,
// and a grant asked for a forgotten one is not made.
const maxShown = 256

// shownOffer is a question and the offer the panel showed with it.
type shownOffer struct {
	q     agentturn.Question
	offer agent.GrantOffer
}

// offer is console.WithQuestionOffer's: the session's offer for q, a
// folder's pass read as its sentence.
func (o *questionOffers) offer(ctx context.Context, q agentturn.Question) client.GrantOffer {
	offer := o.g.QuestionOffer(ctx, q)
	if offer.Rule == "" {
		return client.GrantOffer{}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.shown == nil || len(o.shown) >= maxShown {
		o.shown = map[string]shownOffer{}
	}
	o.shown[q.ID] = shownOffer{q: q, offer: offer}
	return client.GrantOffer{Rule: offer.Rule, Label: offer.Words}
}

// granting is act with the grant a Reply asks for made first, and the
// Reply handed on without it, since client.Direct makes none and says so
// of one it is given. The question is answered either way; where nothing
// more than its call could be granted, the error says so, which the panel
// shows, and is client.ErrNoGrant, so the question is not asked again.
func (o *questionOffers) granting(act client.Controller) client.Controller {
	return func(ctx context.Context, in client.Intent) error {
		r, ok := in.(client.Reply)
		if !ok {
			return act(ctx, in)
		}
		var missed error
		if r.Grant != client.GrantOnce && r.Answer.Action == agenttool.ActionAccept {
			missed = o.grant(ctx, r)
		}
		r.Grant, r.Rule = client.GrantOnce, ""
		// A refused answer is returned alone: beside client.ErrNoGrant
		// the panel would take the question for answered.
		if err := act(ctx, r); err != nil {
			return err
		}
		o.mu.Lock()
		delete(o.shown, r.ID)
		o.mu.Unlock()
		if missed != nil {
			return ungranted{missed}
		}
		return nil
	}
}

// ungranted is why a grant was not made with an answer that was given:
// client.ErrNoGrant in dax's words.
type ungranted struct{ why error }

func (u ungranted) Error() string {
	return "allowed this once, and nothing more was granted: " + u.why.Error()
}

func (u ungranted) Unwrap() []error { return []error{client.ErrNoGrant, u.why} }

// grant makes the grant r asks for: what its question was shown, and only
// while the session still offers exactly that.
func (o *questionOffers) grant(ctx context.Context, r client.Reply) error {
	o.mu.Lock()
	was, ok := o.shown[r.ID]
	o.mu.Unlock()
	// A question's grant is the session's alone.
	if !ok || r.Grant != client.GrantSession || r.Rule != was.offer.Rule || o.g.QuestionOffer(ctx, was.q) != was.offer {
		return errors.New("what was offered is no longer on offer")
	}
	return o.g.GrantQuestion(ctx, was.q, was.offer.Rule)
}

// withModes is act with Shift-Tab's intent (client.NextMode, which
// client.Direct refuses) taken by the session's modes: the next mode,
// at once or from the run's next turn, then changed (the status line's
// redraw). A session with no modes leaves the intent to act.
func withModes(act client.Controller, ctl agent.Controls, changed func()) client.Controller {
	m, ok := ctl.(moder)
	if !ok {
		return act
	}
	return func(ctx context.Context, in client.Intent) error {
		if _, ok := in.(client.NextMode); !ok {
			return act(ctx, in)
		}
		_, err := m.NextMode(ctx)
		if err == nil && changed != nil {
			changed()
		}
		return err
	}
}

// answeredBy is act with by claimed for what the person sends: the
// trigger of a Prompt's and a Queue's input, and of the run an Answer
// resumes, whose notes are what they typed (agentturn.ContextWithTrigger),
// which the record writes as their words and a fold keeps verbatim, and
// the answerer of a Reply (agentturn.ContextWithAnswerer), which the
// record writes beside the answer. The view holds no identity, and the
// front knows the person at its terminal. A message dax composes and
// sends as a line (a template's, an MCP prompt's) carries the layers it
// came from, and is recorded as composed whatever its trigger; a slash
// command runs outside the controller, under no claim.
func answeredBy(act client.Controller, by agentturn.Trigger) client.Controller {
	return func(ctx context.Context, in client.Intent) error {
		switch in.(type) {
		case client.Prompt, client.Queue, client.Answer:
			ctx = agentturn.ContextWithTrigger(ctx, by)
		case client.Reply:
			ctx = agentturn.ContextWithAnswerer(ctx, by)
		}
		return act(ctx, in)
	}
}

// daxAnswer is the control's answer to a call the permission panel
// answered: a refusal in dax's words (agent.Refusal), the same as the
// REPL's, n letting the run go on and s ending it, with the reason
// typed; an approval as agentconsole makes it.
func daxAnswer(a client.CallAnswer) agentturn.Answer {
	switch a.Verdict {
	case client.VerdictRefuse, client.VerdictStop:
		return agent.Refusal(a.CallID, a.Reason, a.Verdict == client.VerdictStop)
	}
	return client.AnswerOf(a)
}

// consoleRun is console.Run's shape, which tests replace.
type consoleRun func(context.Context, client.Record, client.Source, client.Controller, ...console.Option) error

// runConsole runs the terminal client over a record, a source of the
// session's events and a controller, with dax's input: a slash line is
// a command run through t and ctl, as in the REPL, and /quit ends the
// client by ending the context it runs under, which is the user
// leaving, not a failure. The local client and dax attach share it.
func runConsole(ctx context.Context, run consoleRun, rec client.Record, src client.Source, act client.Controller, t agentturn.Control, ctl agent.Controls, opts []console.Option) error {
	if run == nil {
		run = console.Run
	}
	cctx, quit := context.WithCancel(ctx)
	defer quit()
	// Every intent's context carries the view's own, which a context
	// the client detaches from its cancellation still holds, so a
	// controller can tell an intent sent after the user left (viewLeft).
	cctx = context.WithValue(cctx, viewKey{}, cctx)
	var quitting atomic.Bool
	opts = append([]console.Option{
		console.WithSubmit(submitLine(t, ctl, func() { quitting.Store(true); quit() })),
	}, opts...)
	if fn := pasteImage(ctl); fn != nil {
		// A paste of an image the clipboard holds goes in the line as
		// [image #n] (dax attach's controls take none).
		opts = append(opts, console.WithPasteAttachment(fn))
	}
	err := run(cctx, rec, textQuestions{explained{src}}, act, opts...)
	if quitting.Load() && ctx.Err() == nil {
		return nil
	}
	return err
}

type viewKey struct{}

// viewLeft reports whether ctx is an intent's from a view the user has
// left: the context runConsole ran the client under is done. The client
// aborts at exit twice, the second time under a context detached from
// its cancellation (agentconsole v0.0.16), whose own Err is nil.
func viewLeft(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	v, ok := ctx.Value(viewKey{}).(context.Context)
	return ok && v.Err() != nil
}

// explained is src with a run's error said in words where dax explains
// it (render.Explain: a request the key's credit cannot cover), which
// the terminal client shows as the run's error. The error still wraps
// the original, and the record holds the original whole.
type explained struct{ client.Source }

func (x explained) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	return x.Source.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.RunEnd); ok && e.Err != nil {
			if s, ok := render.Explain(e.Err, true); ok {
				c := *e
				c.Err = explainedError{s, e.Err}
				ev = &c
			}
		}
		return fn(ctx, ev)
	})
}

// explainedError is err said as text.
type explainedError struct {
	text string
	err  error
}

func (e explainedError) Error() string { return e.text }
func (e explainedError) Unwrap() error { return e.err }

// textQuestions is src with dax's question for text
// (extension.TextQuestion) shown to the terminal client without its
// form, which the client cannot fill, and with a hint: it answers such
// a question as any other, a with the text typed as the note, y for a
// bare yes, n to refuse, and the session takes the note as the answer.
type textQuestions struct{ client.Source }

func (t textQuestions) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	return t.Source.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			if extension.IsTextQuestion(q.Elicitation) {
				c := *q
				c.Elicitation.Schema = nil
				c.Elicitation.Message += textHint
				ev = &c
			}
		}
		return fn(ctx, ev)
	})
}

// textHint is what the terminal client adds to dax's question for text,
// whose keys are those of a yes-or-no question.
const textHint = " (press a and type your answer, y for yes, n to refuse)"

// submitLine is what the terminal client does with a line the user
// submits: a slash line is run as a command, its output the reply shown
// over the input, and anything else is a prompt, or a steer while a run
// goes.
func submitLine(t agentturn.Control, ctl agent.Controls, quit func()) func(context.Context, console.Line) (console.Submit, error) {
	return func(ctx context.Context, l console.Line) (console.Submit, error) {
		if isCommand(l.Text) {
			r, err := command(ctx, t, ctl, l.Text, l.Running)
			if r.quit {
				quit()
			}
			// The client shows an error on one row.
			if unknown := (*unknownCommandError)(nil); errors.As(err, &unknown) {
				err = unknown.brief()
			}
			if err == nil && len(r.send) > 0 {
				if l.Running {
					return console.Submit{Steer: r.send}, nil
				}
				return console.Submit{Prompt: r.send}, nil
			}
			return console.Submit{Reply: r.out}, err
		}
		// The line, the images pasted in it at their place, and the MCP
		// resources it mentions attached.
		l.Text = userText(l.Text)
		var content openresponses.Contents
		if len(l.Attachments) > 0 {
			content = l.Content()
		}
		items, err := typedItems(ctx, ctl, l.Text, content)
		if err != nil {
			return console.Submit{}, err
		}
		if l.Running {
			return console.Submit{Steer: items}, nil
		}
		return console.Submit{Prompt: items}, nil
	}
}

// flush prints the warnings held while the client had the screen,
// with -v the notes dax buffered, and then the command that resumes
// the session.
func (f *tuiFront) flush(out io.Writer, si agent.Info) {
	fmt.Fprint(out, f.warnings.take())
	f.mu.Lock()
	notes := f.log
	f.log = nil
	f.mu.Unlock()
	if f.info.Verbose {
		for _, l := range notes {
			fmt.Fprintln(out, view.Clean(l))
		}
	}
	if l := strings.TrimSpace(besideLines(si)); l != "" {
		fmt.Fprintln(out, l)
	}
	if si.Recorded {
		fmt.Fprintln(out, resumeLine(f.info.Name, si.ID))
	}
}

// besideLines are a line, each after a newline, for what an extension spent on
// the model so far that the counts of the conversation leave out.
func besideLines(si agent.Info) string {
	var b strings.Builder
	for _, s := range si.Beside {
		fmt.Fprintf(&b, "\n%s asked the model beside the conversation, not counted in its tokens, cost and limits: %d requests, %d tokens in (%d cached), %d out",
			view.CleanLine(s.Name), s.Requests, s.Input, s.Cached, s.Output)
	}
	return b.String()
}

// sessionLine is the start line naming the session: its ID, and its
// name (/name) when it has one.
func sessionLine(si agent.Info) string {
	if si.Name != "" {
		return "session " + si.ID + " " + strconv.Quote(view.Clean(si.Name))
	}
	return "session " + si.ID
}

// resumeLine is what the terminal client leaves on the terminal when it
// exits, for the program called name.
func resumeLine(name, id string) string {
	return "To resume this session: " + view.Clean(name) + " --resume " + view.Clean(id)
}

// Abandon is for a session that could not be opened after Prepare: the
// warnings held back for the screen are printed, since the screen is
// not coming.
func (f *tuiFront) Abandon() {
	if f.restore != nil {
		f.restore()
		f.restore = nil
	}
	w := f.errOut
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprint(w, f.warnings.take())
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.log {
		fmt.Fprintln(w, view.Clean(l))
	}
}

// callTimeout is console.WithCallTimeout: a bash call's limit, its
// timeout_seconds or bash's default, and 0, no limit shown, for any
// other tool or arguments that do not decode.
func callTimeout(c view.Call) time.Duration {
	if c.Name != "bash" {
		return 0
	}
	var args tool.BashArgs
	if json.Unmarshal([]byte(c.Args), &args) != nil {
		return 0
	}
	return args.Limit()
}

// titleIDRunes is how much of a session's ID the terminal's title
// shows when the session has no name.
const titleIDRunes = 8

// terminalTitle is console.WithTitle: "dax · <session> · <state>", the
// session its name (/name), else the start of its ID. In a herdr pane
// herdr's own title (herdr.go) is the pane's label in herdr, a report
// of its own; this is the terminal's title, which a tab or another
// multiplexer shows, so the two do not meet.
func terminalTitle(program string, name func() string) func(console.Title) string {
	return func(t console.Title) string {
		s := name()
		if s == "" {
			s = t.Session
			if r := []rune(s); len(r) > titleIDRunes {
				s = string(r[:titleIDRunes])
			}
		}
		s = clipTitle(s)
		parts := []string{program}
		if s != "" {
			parts = append(parts, s)
		}
		if t.State != "" {
			parts = append(parts, string(t.State))
		}
		return strings.Join(parts, " · ")
	}
}

// withMCPRenderers is rs with toolrender's for the MCP tools connected as
// the session is shown that rs does not draw.
func withMCPRenderers(rs toolview.Renderers, tools []agentkit.ToolOrigin) toolview.Renderers {
	var names []string
	for _, t := range tools {
		if _, drawn := rs[t.Name]; !drawn && strings.HasPrefix(t.Name, "mcp__") {
			names = append(names, t.Name)
		}
	}
	if len(names) == 0 {
		return rs
	}
	out := toolrender.MCP(names...)
	maps.Copy(out, rs)
	return out
}
