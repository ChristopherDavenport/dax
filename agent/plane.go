package agent

// This file is the session's human or autonomous plane: the session as
// agentturn's control contract, which a front, a controller or a wire
// drives, dax's own controls beside it, and Drive, a controller that
// answers by rule.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	wstools "github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/internal/askedby"
	"github.com/ChristopherDavenport/dax/internal/cutcall"
	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

// ErrHeld is what Prompt returns while calls a stopped session held for
// approval wait for an answer: nobody has said whether they may run, so
// they are answered first, with Resume, and the prompt goes in as a
// steer of that run (Drive does both).
var ErrHeld = errors.New("calls held for approval when the session stopped wait for an answer")

// The Session is its agent as agentturn's control contract, the human
// or autonomous plane a front, a controller that answers by rule
// (Drive) or a wire holds: the kit's control of the agent
// (agentkit.Control: the run context, the engine's release of held
// calls, the queued entries, the questions as events, the head move)
// with dax's own rules as a controller on top:
//
//   - Prompt answers the calls an abort or a restart left unanswered
//     ahead of its items, with what is known of them (cut off and may
//     have run; never reached its tool), in the same model call, and
//     refuses with ErrHeld while calls a stopped session held for
//     approval wait on a person. Held calls that wait on nobody it goes
//     past: they do not run, and the model reads so with the prompt;
//   - Prompt and Resume release, with no answers, the calls the run they
//     started ended waiting on that the engine held beside a call it
//     asked no one about (one it refused, one it could not evaluate),
//     which no front has a question for;
//   - Resume answers a pending call no one waits on (one an abort cut
//     off) the same way, beside the answers it is given;
//   - a tool's question, a request for information, is put to no front,
//     whatever it asks: it is cancelled by policy, with a line to the
//     person;
//   - a permission nobody can answer, with no front answering
//     (Answering), or for an A2A caller's conversation no view attached
//     (Viewing), is not asked: a call's is cancelled, a sub-agent's call
//     the policy asks about staying deferred, so the call that started
//     it fails input-required (agentturn RFC 0001 Composition), and a
//     held task's waits until somebody can answer, except under -p.
//
// Permissions asked while a call runs are agentturn.Question events,
// answered with Reply; what the user says with an answer is its Note.
var _ agentturn.Control = (*Session)(nil)

// Permission is a call a run left for a person to answer.
type Permission struct {
	Call *openresponses.FunctionCall
	// Reason is the policy's question, with what it was asking about:
	// the rule, the secret path, the git config key, the part of a
	// command line.
	Reason string
}

// Agent is the session's one agent, for what the control contract does
// not carry: its configuration. Drive the session through the Session
// itself, whose rules a run on the agent would go around.
func (s *Session) Agent() *agentturn.Agent { return s.ag }

// Record is the store the session is written to, as a view follows it
// (Follow from Info's ID), or nil for a store that cannot be followed.
// A session nothing is kept of is written to memory and followed the
// same way.
func (s *Session) Record() agentsession.Follower {
	f, _ := s.store.(agentsession.Follower)
	return f
}

// Recorder is the recorder writing the session, for a view that follows
// it (agentconsole's client.RecordOf).
func (s *Session) Recorder() *session.Recorder { return s.Kit.Recorder() }

// RunContext puts on ctx what the kit expects of a run it records: its
// recorder, the session's ID for the model calls, the session for
// memory a run writes and the reasoning attribution of the branch the
// head was last moved to (agentkit.Control.RunContext). Prompt and
// Resume use it.
func (s *Session) RunContext(ctx context.Context) context.Context { return s.ctl.RunContext(ctx) }

// Prompt implements agentturn.Control, answering the calls an abort or
// a restart left unanswered first and refusing with ErrHeld while held
// calls wait on a person (HeldPermissions). Held calls that wait on no
// one, as after a restart under rules that deny the call that was asked
// about, do not run because somebody typed something else: the model reads
// with the prompt that they did not run, and why. A run that ends waiting
// on held calls alone is the same turn, and goes on (releaseAlone).
func (s *Session) Prompt(ctx context.Context, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	s.heard(ctx)
	pending := s.ag.State().Pending
	if len(HeldPermissions(s)) > 0 {
		return nil, ErrHeld
	}
	// The model a mode switch asked for (plan_model), then the
	// extensions' BeforePrompt hooks, the person being here.
	s.modelBeforeRun()
	s.promptHooks(ctx)
	outs := make([]openresponses.Item, 0, len(pending)+len(items)+1)
	// The kit answers held calls (agentkit.Control.Prompt), but not beside
	// one that was cut off, and it would ask about a removed tool's.
	if slices.ContainsFunc(pending, func(p agentturn.PendingCall) bool { return !held(p) || s.retired(p.Call.Name) }) {
		for _, p := range pending {
			outs = append(outs, s.passed(p))
		}
	}
	outs = append(outs, items...)
	// The background note goes last, so the cached prefix holds.
	note, told := s.backgroundNote(ctx)
	if note != nil {
		outs = append(outs, note)
	}
	end, err := s.ctl.Prompt(ctx, outs...)
	if errors.Is(err, agentturn.ErrInputRequired) && len(HeldPermissions(s)) > 0 {
		// The kit read the held calls again, and the rules of now ask
		// about one.
		return nil, ErrHeld
	}
	if err == nil || end != nil {
		told()
	}
	return s.releaseAlone(ctx, end, err)
}

// passed is the output for a pending call the conversation goes past.
func (s *Session) passed(p agentturn.PendingCall) *openresponses.FunctionCallOutput {
	switch {
	case !held(p):
		return cutcall.Answer(p)
	case s.retired(p.Call.Name):
		// A held call of a removed tool waits on nobody (HeldPermissions):
		// the model is told what it is told of any unknown tool, in
		// agentturn's words.
		return openresponses.MarkError(openresponses.NewFunctionCallOutput(p.Call.CallID, "Error: "+unknownTool(p.Call.Name)))
	}
	return openresponses.NewFunctionCallOutput(p.Call.CallID, passedOverOutput)
}

// Resume implements agentturn.Control: the answers go through the
// kit's engine, which releases the calls it only held beside the ones
// asked about, and a pending call no one waits on is answered with
// what is known of it.
func (s *Session) Resume(ctx context.Context, answers ...agentturn.Answer) (*agentturn.RunEnd, error) {
	end, err := s.resume(ctx, answers...)
	return s.releaseAlone(ctx, end, err)
}

// releaseAlone resumes, with no answers, a run that ended waiting on
// held calls alone: the engine held each beside a sibling it asked no
// one about, one it refused or could not evaluate, so Permissions lists
// nothing, no front has a question to show, and without a release the
// turn would stop there. The kit's engine releases them
// (agentkit.Control.Resume), as it would beside an answered ask. It stops
// once a run ends otherwise, waits on a person, or leaves the same calls
// pending. Calls a restart left are not end's: Prompt goes past those.
func (s *Session) releaseAlone(ctx context.Context, end *agentturn.RunEnd, err error) (*agentturn.RunEnd, error) {
	for err == nil && heldAlone(end) && len(s.Permissions(end)) == 0 {
		before := pendingIDs(end)
		end, err = s.resume(ctx)
		if err == nil && heldAlone(end) && slices.Equal(pendingIDs(end), before) {
			break
		}
	}
	return end, err
}

// heldAlone reports whether end is a run that stopped for input with
// every pending call deferred before it was dispatched.
func heldAlone(end *agentturn.RunEnd) bool {
	return end != nil && end.Reason == agentturn.ReasonInputRequired && len(end.Pending) > 0 &&
		!slices.ContainsFunc(end.Pending, func(p agentturn.PendingCall) bool { return p.Call == nil || !held(p) })
}

// pendingIDs are the IDs of end's pending calls, in its order.
func pendingIDs(end *agentturn.RunEnd) []string {
	ids := make([]string, 0, len(end.Pending))
	for _, p := range end.Pending {
		ids = append(ids, p.Call.CallID)
	}
	return ids
}

// resume is Resume, without releasing the calls held alone after it.
func (s *Session) resume(ctx context.Context, answers ...agentturn.Answer) (*agentturn.RunEnd, error) {
	given := map[string]bool{}
	for _, a := range answers {
		given[a.CallID] = true
	}
	s.modelBeforeRun()
	s.actModel(answers)
	for _, p := range s.ag.State().Pending {
		if !given[p.Call.CallID] && (!held(p) || s.retired(p.Call.Name)) {
			answers = append(answers, agentturn.Output(s.passed(p)))
		}
	}
	return s.ctl.Resume(ctx, answers...)
}

// Permissions are the calls a run that ended for input left for a
// person, each with the policy's question and the part of the call it
// is about: not the calls the engine holds beside them, which Resume
// releases.
func (s *Session) Permissions(end *agentturn.RunEnd) []Permission {
	var out []Permission
	for _, p := range s.ctl.Permissions(end) {
		reason := about(p.Reason, p.Subject)
		if p.Call != nil {
			// With two or more workspaces, where the call acts, first
			// (workspaces.go).
			reason = inWorkspace(s.actsIn(p.Call.Name), reason)
		}
		out = append(out, Permission{Call: p.Call, Reason: reason})
	}
	return out
}

// about adds to a question the part of the call it is about, unless it
// names it already.
func about(reason, subject string) string {
	if subject == "" || strings.Contains(reason, subject) {
		return reason
	}
	if reason == "" {
		return "about: " + subject
	}
	return reason + "; about: " + subject
}

// Queue implements agentturn.Control: each item is on the record, as a
// queued entry, before it returns.
func (s *Session) Queue(ctx context.Context, mode agentturn.QueueMode, items ...openresponses.Item) error {
	s.heard(ctx)
	return s.ctl.Queue(ctx, mode, items...)
}

// Deliver implements agentturn.Deliverer: the items join the run in
// flight, or start the run that takes them, each on the record as a
// queued entry first (agentkit's Control.Deliver). While calls wait on
// a person it starts none (agentturn.ErrInputRequired), and the Resume
// that answers them takes the items, so a delivery never settles what
// the policy held. A view steers through it without waiting for the
// next prompt.
func (s *Session) Deliver(ctx context.Context, items ...openresponses.Item) (bool, *agentturn.RunEnd, error) {
	s.heard(ctx)
	items, told := s.withNote(ctx, items)
	started, end, err := s.ctl.Deliver(ctx, items...)
	if err == nil || end != nil {
		told()
	}
	return started, end, err
}

// Accept implements agentturn.Accepter: Deliver in two steps, returning
// once the items are queued, so an attached view's steer is taken while
// a quiet tool runs rather than held behind it (agentconsole's
// client.Direct sends a steer through it). The run it may start goes on
// ctx's values without its cancellation, and only Abort ends it.
func (s *Session) Accept(ctx context.Context, items ...openresponses.Item) (*agentturn.Delivery, error) {
	s.heard(ctx)
	items, told := s.withNote(ctx, items)
	d, err := s.ctl.Accept(ctx, items...)
	if err == nil {
		told()
	}
	return d, err
}

// withNote is items with the background note last when they start a
// run: with one going they steer it, and a steer adds no note.
func (s *Session) withNote(ctx context.Context, items []openresponses.Item) ([]openresponses.Item, func()) {
	if !s.idle() {
		return items, func() {}
	}
	note, told := s.backgroundNote(ctx)
	if note == nil {
		return items, told
	}
	return append(slices.Clone(items), note), told
}

var (
	_ agentturn.Deliverer = (*Session)(nil)
	_ agentturn.Accepter  = (*Session)(nil)
)

// Abort implements agentturn.Control.
func (s *Session) Abort() { s.ctl.Abort() }

// State implements agentturn.Control.
func (s *Session) State() agentturn.State { return s.ctl.State() }

// Subscribe implements agentturn.Control. The recorder subscribed
// first, so an entry is in the store before a subscriber sees the event
// that wrote it.
func (s *Session) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	return s.ctl.Subscribe(fn)
}

// Reply implements agentturn.Control: it answers a question asked
// while a call runs. A question no longer waiting is an error. Who
// answered is the answerer ctx names (agentturn.ContextWithAnswerer),
// which the record writes beside the answer: a front names the person
// it took the answer from (AtTerminal), and a reply that names nobody
// is unattributed. The run's own context, which a Question event is
// delivered with, names who started the run, not who answers.
func (s *Session) Reply(ctx context.Context, id string, answer agenttool.Answer) error {
	return s.ctl.Reply(ctx, id, answer)
}

// AtTerminal is the person at this terminal, as who answered a
// question: a front that takes the answer from them names it on
// Reply's context with agentturn.ContextWithAnswerer.
var AtTerminal = agentturn.Trigger{Kind: "human", Source: "terminal"}

// ContinueFrom moves the session's head to the entry: the next prompt
// continues the conversation from there, on a branch of the session,
// with the skill grants of that branch (agentkit.Control.ContinueFrom),
// and the branch's unclaimed prompts kept through a fold, as a resume
// keeps them.
func (s *Session) ContinueFrom(ctx context.Context, entryID string) error {
	if err := s.ctl.ContinueFrom(ctx, entryID); err != nil {
		return err
	}
	s.claimUnclaimed()
	// The branch goes on with the model it last ran, as a resumed
	// session does (recorded.go): the catalogue entry recorded there
	// when the catalogue still has it, as the catalogue now has it, else
	// the model id.
	if sess := s.Kit.Session(); sess != nil {
		model, target, moved := recordedModelAt(sess, entryID), "", false
		if e := s.opts.entryNamed(recordedEntryAt(sess, entryID)); e != nil {
			model, target = e.Model, e.Name
			moved = e.Name != s.ModelEntry() || e.Model != s.Model()
		} else {
			target, moved = model, model != "" && model != s.Model()
		}
		if moved {
			if err := s.priced(model); err != nil {
				return fmt.Errorf("the head moved, and the model is still %s: %w", s.Model(), err)
			}
			if err := s.SetModel(target); err != nil {
				return fmt.Errorf("the head moved, and the model is still %s: %w", s.Model(), err)
			}
		}
		// And with the sub-agent model the branch last named, when it
		// names one and it has a price.
		if sub := recordedSubagentModel(sess, entryID); sub != "" && sub != s.SubagentModel() && s.priced(sub) == nil {
			s.live.mu.Lock()
			s.live.sub = sub
			s.live.mu.Unlock()
		}
	}
	return nil
}

// Answering says a front answers the questions asked while a call
// runs, until the returned func is called. With none answering, a
// permission is not asked: it is cancelled (a held task's waits, except
// under -p and an A2A caller's), and a sub-agent's call
// the policy asks about stays deferred, the call that started it failing
// input-required, naming the call, for the main agent's model.
func (s *Session) Answering() (done func()) {
	s.answering.Add(1)
	s.wakeQuestions()
	var once sync.Once
	return func() { once.Do(func() { s.answering.Add(-1) }) }
}

// arrivals is how a question waiting for somebody to answer it learns
// that somebody may: next is closed at the next arrival.
type arrivals struct {
	mu   sync.Mutex
	next chan struct{}
}

// arrival is closed at the next front that starts answering (Answering)
// or view that attaches (Viewing). A waiter takes it before it asks, so
// that one arriving between the ask and the wait is not missed.
func (s *Session) arrival() <-chan struct{} {
	s.arrivals.mu.Lock()
	defer s.arrivals.mu.Unlock()
	if s.arrivals.next == nil {
		s.arrivals.next = make(chan struct{})
	}
	return s.arrivals.next
}

// wakeQuestions has every waiting question asked again, now that
// somebody may answer it.
func (s *Session) wakeQuestions() {
	s.arrivals.mu.Lock()
	defer s.arrivals.mu.Unlock()
	if s.arrivals.next != nil {
		close(s.arrivals.next)
		s.arrivals.next = nil
	}
}

// ask puts a question to the fronts answering, as an agentturn.Question
// event, naming the A2A caller's conversation it comes from, if any
// (forPeer); errNoOne when none is, and for an A2A caller's question
// when no view is attached, or when the last one goes while it waits
// (peerAsk).
func (s *Session) ask(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	if s.answering.Load() == 0 {
		return agenttool.Answer{}, errNoOne
	}
	ctx, done, ok := s.peerAsk(ctx)
	if !ok {
		return agenttool.Answer{}, errNoOne
	}
	defer done()
	q.Message = forPeer(ctx, q.Message)
	return orNoOne(ctx)(s.ag.QuestionElicitor()(ctx, q))
}

// errNoOne is a question asked with no front answering questions.
var errNoOne = errors.New("nobody is answering questions")

// askedWords is the question put for call, whose own words are message, and
// whether it is a sub-agent's of this session. Where the call acts, in a
// session with two or more workspaces, is said in dax's words before any a
// tool or another agent wrote (workspaces.go). A sub-agent's question says
// it already, from the sub-agent's view, and another agent's call acts in
// none of them.
func (s *Session) askedWords(call agentturn.AskedCall, message string) (string, bool) {
	var reason string
	if call.Decision != nil {
		reason = call.Decision.Reason
	}
	switch {
	case call.Parent == "" && isChildAsk(reason) && !s.theirs(call, reason):
		// A sub-agent's call (agentturn.Ask puts it, as dax-memory's pass
		// does): the question is dax's own text, the sub-agent and the
		// policy's reason, as before agentturn.Ask framed it.
		return reason, true
	case call.Parent != "":
		if name := s.actsIn(call.Name); name != "" && call.Callee == "" {
			return "a tool in " + name + " asks: " + message, false
		}
		return "a tool asks: " + message, false
	case call.Callee == "":
		return inWorkspace(s.actsIn(call.Name), message), false
	}
	return message, false
}

// elicit is the session's ToolElicitor, which is for permission and for a
// page to open: a call the policy asks about (agentturn.Ask puts it, the call
// on the context) goes to the fronts answering as a question event, and so
// does a URL question (askPage). Any other ask is a tool's request for
// information, which only the model it works for answers, as the tool's
// result: it is cancelled by policy, unshown, with a line to the person.
func (s *Session) elicit(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	if q.URL != "" {
		return s.askPage(ctx, q)
	}
	nobody := agenttool.Answer{Action: agenttool.ActionCancel, By: agenttool.ByPolicy}
	call, asked := agentturn.AskedCallFrom(ctx)
	if !asked {
		s.opts.log("[%s asks you a question; dax does not put a tool's question to you: %s]", askingTool(ctx), clipRunes(view.CleanLine(q.Message), maxToolQuestion))
		return nobody, nil
	}
	message, child := s.askedWords(call, q.Message)
	q.Message = message
	if child {
		// The fronts show the call as the sub-agent made it: the stamp
		// its facts claim added for the run is dax's, not the call's.
		call.Args = s.unstamped(call.Name, call.Args)
		ctx = agentturn.ContextWithAskedCall(ctx, call)
	}
	// A held task's permission waits for somebody who can answer it,
	// however long, on the goroutine that asks for its task alone: ctx
	// ends it when the task withdraws the question, or ends. Under -p
	// nobody will, and an A2A caller, who cannot see what its task waits
	// for, is told at once.
	_, task := agentturn.TaskQuestionFrom(ctx)
	_, caller := callerOf(ctx)
	waits := (task || heldtask.Is(ctx)) && !s.opts.OneShot && !caller
	ans, gone, err := s.askWaiting(ctx, q, waits)
	switch {
	case gone != nil:
		return agenttool.Answer{}, gone
	case err != nil:
		// Nobody answered: a rule's cancel, not the person's, which the
		// record would otherwise name as theirs.
		return nobody, nil
	case ans.Action == agenttool.ActionAccept && ans.Content == nil:
		// A yes asks for no field, and MCP wants the content anyway.
		ans.Content = json.RawMessage(`{}`)
	}
	return ans, nil
}

// askWaiting is ask, waiting, when waits, until somebody can be asked. gone
// is ctx's error when it ended during that wait; err is ask's.
func (s *Session) askWaiting(ctx context.Context, q agenttool.Elicitation, waits bool) (ans agenttool.Answer, gone, err error) {
	for {
		arrived := s.arrival()
		ans, err = s.ask(ctx, q)
		if !waits || !errors.Is(err, errNoOne) {
			return ans, nil, err
		}
		select {
		case <-arrived:
		case <-ctx.Done():
			return agenttool.Answer{}, ctx.Err(), nil
		}
	}
}

// maxToolQuestion bounds a tool's unasked question in the line about it,
// in runes.
const maxToolQuestion = 200

// clipRunes is text cut to n runes, marked when it was.
func clipRunes(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// askingTool names the tool whose call ctx is (askedby.From).
func askingTool(ctx context.Context) string {
	if name := askedby.From(ctx).Tool; name != "" {
		return "the tool " + view.CleanLine(name)
	}
	return "a tool"
}

// Controls are dax's own controls of a session, beside agentturn's
// control contract: what a front's slash commands do and what its start
// lines show. They are a product's, not every agent's, so they are not
// part of the contract: the model and the reasoning setting, the MCP
// servers, and the session's assembly. A wire to a remote front carries
// them beside it (front/control's commands); the Session is their
// in-process implementation.
type Controls interface {
	// SetModel changes the model for later runs, and for the
	// sub-agents that run the main model.
	SetModel(name string) error
	// SetSubagentModel changes the sub-agent model, which peers created
	// from now on run (/model subagent <name>).
	SetSubagentModel(name string) error
	// SetThink turns reasoning on or off for later runs.
	SetThink(on bool) error
	// AddMCP starts a stdio MCP server whose tools are offered from the
	// next run as mcp__<name>__<tool>, returning the label RemoveMCP
	// takes.
	AddMCP(ctx context.Context, name, command string) (string, error)
	// RemoveMCP closes a server AddMCP started.
	RemoveMCP(label string) error
	// Info is what the session is: its ID, where it is kept, the tools
	// it was assembled with, what its instruction layers left out and
	// its MCP servers.
	Info() Info
}

// Info describes a session for a front's start lines.
type Info struct {
	// ID is the session's ID. Recorded is false for a session nothing
	// is kept of (no store), whose ID names nothing after it closes.
	ID       string
	Recorded bool
	// Name is its name (/name), empty for none.
	Name string `json:",omitempty"`
	// Path is its directory in a local store; empty otherwise.
	Path    string
	Tools   []agentkit.ToolOrigin
	Omitted []agentkit.Omission
	// AgentsMDBudget is the bound in bytes the AGENTS.md chain was read
	// under, 0 when it was not read; AgentsMDProject is the project's
	// own bound (its agents_md_budget) when that was the tighter one,
	// so a file Omitted over budget was the project's to leave out.
	AgentsMDBudget  int64 `json:",omitempty"`
	AgentsMDProject int64 `json:",omitempty"`
	// Workspace says where its tools act: the kind, the ref and the
	// root.
	Workspace workspace.Descriptor
	// MCP are its MCP servers, each with where it runs and what it is
	// for, listed the same wherever it runs.
	MCP []MCPServerInfo
	// Loaded are the held-back tools the person's conversation has
	// loaded with tool_search, in the order it loaded them; a tool in
	// Tools with Deferred set and not here is listed to the model by
	// name alone.
	Loaded []string `json:",omitempty"`
	// Beside is what extensions spent on the session's model past its limits,
	// which no count of the conversation holds.
	Beside []Spend `json:",omitempty"`
	// Policy is the policy in force, nil for a session with none.
	Policy *PolicyInfo
}

var _ Controls = (*Session)(nil)

// Info implements Controls.
func (s *Session) Info() Info {
	return Info{ID: s.ID(), Recorded: s.recorded, Name: s.Name(), Path: s.Path(), Tools: s.Tools(), Omitted: s.Omitted(), AgentsMDBudget: s.agentsMDBudget, AgentsMDProject: s.agentsMDProject, Workspace: s.ws.Descriptor(), MCP: s.mcpServers(), Loaded: s.loadedTools(), Beside: s.spending.spent(), Policy: s.policyInfo()}
}

// Rules are an autonomous controller's answers: what Drive says to each
// question a run asks, in place of a person.
type Rules struct {
	// Permit decides a call the policy asked about: allow, or refuse,
	// with a note the model is told either way, whether a refusal ends
	// the run, who decided, and how far an approval reaches (a grant
	// for the session or kept for the project, of the rule the session
	// offers, Session.GrantOffer). reason is the policy's question. Nil
	// refuses every call.
	Permit func(call *openresponses.FunctionCall, reason string) PermitAnswer
	// Reply answers a question asked while a call runs: a sub-agent's
	// call the policy asks about (q.Call), a tool's own question. What
	// it says with the answer is its Note, which the model is told of an
	// answer about a call. Nil leaves the questions unasked: a
	// sub-agent's call stays deferred, the call that started it failing
	// input-required, and a tool's question is cancelled.
	Reply func(q agentturn.Question) agenttool.Answer
	// Refused, when set, is told of each call Permit refused.
	Refused func(call *openresponses.FunctionCall)
	// By, when set, names who gave the reply Reply has just given to q,
	// written beside the answer (agentturn.ContextWithAnswerer):
	// AtTerminal for a person's answer, a trigger of the controller's
	// own for a rule's. It is asked per reply, so rules that ask a
	// person and answer for them when nobody can (a decline at the end
	// of the input) name the person only for what the person said. The
	// zero Trigger, or a nil By, leaves the reply unattributed.
	By func(q agentturn.Question) agentturn.Trigger
}

// PermitAnswer is a controller's answer to a call the policy asked
// about.
type PermitAnswer struct {
	// Allow runs the call; Note is what the model is told with the
	// answer, either way.
	Allow bool
	Note  string
	// Stop, for a refusal, ends the run (Refusal with stop) rather than
	// going on to the model.
	Stop bool
	// By names who decided, the decider the record writes:
	// agentpolicy.ByHuman ("") for a person's answer, ByPolicy for the
	// controller's own rule, such as a refusal because nobody was left
	// to ask (the end of -p's input, its --timeout). A rule's refusal
	// tells the model nobody answered, not that the user denied the
	// call.
	By string
	// Grant, for an approval, is how far it reaches, and Rule the rule
	// the session offered for the call (Session.GrantOffer). Drive makes
	// the grant through the control when it is a Session, before the
	// Resume that answers the call, and only for a person's answer (By
	// ByHuman): a rule's approval is once.
	Grant GrantKind
	Rule  string
}

// AnswerQuestions answers every question c asks with r.Reply, naming who
// did with r.By, until the returned func is called. Drive does so while it
// runs; a controller whose agent has tasks, which may ask after their run
// ended, does so for as long as it waits for them, and gives Drive no Reply.
// A nil Reply answers none.
func AnswerQuestions(ctx context.Context, c agentturn.Control, r Rules) (stop func()) {
	if r.Reply == nil {
		return func() {}
	}
	done := func() {}
	if a, ok := c.(interface{ Answering() func() }); ok {
		done = a.Answering()
	}
	unsubscribe := c.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			q := *q
			// The rules may wait on a person: they answer off the
			// event's delivery, so an abort is not held up behind
			// them.
			go func() {
				ans := r.Reply(q)
				// A reply goes under ctx, naming who gave it, not the
				// event's, which names who started the run.
				rctx := ctx
				if r.By != nil {
					if by := r.By(q); by.Kind != "" || by.Ref != "" || by.Source != "" {
						rctx = agentturn.ContextWithAnswerer(ctx, by)
					}
				}
				c.Reply(rctx, q.ID, ans)
			}()
		}
		return nil
	})
	return func() { unsubscribe(); done() }
}

// Drive is the human or autonomous plane as a controller that answers
// by rule: it prompts c with items and runs until the agent is idle,
// answering every permission with r.Permit and every question with
// r.Reply, and returns how the last run ended. It holds nothing but
// agentturn's control contract, so it drives a session in this process
// or one behind a wire alike. Calls a stopped session held for
// approval are put to r.Permit first, and items go in as a steer of the
// run that answers them. With none left to ask about, items are a prompt,
// which goes past the calls held (Session.Prompt).
func Drive(ctx context.Context, c agentturn.Control, r Rules, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	defer AnswerQuestions(ctx, c, r)()
	permit := func(call *openresponses.FunctionCall, reason string) agentturn.Answer {
		var pa PermitAnswer
		if r.Permit != nil {
			pa = r.Permit(call, reason)
		}
		note, by := pa.Note, pa.By
		if by == "" {
			by = agentpolicy.ByHuman
		}
		if pa.Allow {
			// A grant is a person's to make: a rule's approval is once.
			if pa.Grant != GrantOnce && by != agentpolicy.ByHuman {
				fmt.Fprintf(warnings{}, "dax: %s approved once: a grant is a person's, and %s decided\n", call.Name, by)
			} else if pa.Grant != GrantOnce {
				g, ok := c.(interface {
					Grant(context.Context, string, GrantKind, string) error
				})
				switch {
				case !ok:
					fmt.Fprintf(warnings{}, "dax: %s approved once: this session cannot grant %s\n", call.Name, pa.Rule)
				default:
					if err := g.Grant(ctx, call.CallID, pa.Grant, pa.Rule); err != nil {
						fmt.Fprintf(warnings{}, "dax: %s approved once: %v\n", call.Name, err)
					}
				}
			}
			a := agentturn.Approve(call.CallID).WithBy(by)
			if note != "" {
				a = a.WithNote(note)
			}
			return a
		}
		if r.Refused != nil {
			r.Refused(call)
		}
		stop := pa.Stop
		if by != agentpolicy.ByHuman {
			o := openresponses.MarkError(openresponses.NewFunctionCallOutput(call.CallID, unansweredOutput))
			if stop {
				return agentturn.Refuse(o).WithBy(by)
			}
			return agentturn.Output(o).WithBy(by)
		}
		return Refusal(call.CallID, note, stop)
	}
	// Drive's items are the run's task: a fold keeps them verbatim,
	// though they claim no person.
	pinTasks(c, items)
	var end *agentturn.RunEnd
	var err error
	perms := HeldPermissions(c)
	if len(perms) > 0 || len(items) == 0 && slices.ContainsFunc(c.State().Pending, held) {
		// Only the calls that wait on a person are put to r.Permit; the
		// ones held beside them are released by the answers.
		var answers []agentturn.Answer
		for _, p := range perms {
			answers = append(answers, permit(p.Call, p.Reason))
		}
		if len(items) > 0 {
			if err := c.Queue(ctx, agentturn.QueueSteer, items...); err != nil {
				return nil, err
			}
		}
		end, err = c.Resume(ctx, answers...)
	} else {
		end, err = c.Prompt(ctx, items...)
	}
	for err == nil && end.Reason == agentturn.ReasonInputRequired {
		var answers []agentturn.Answer
		for _, p := range PermissionsOf(c, end) {
			answers = append(answers, permit(p.Call, p.Reason))
		}
		end, err = c.Resume(ctx, answers...)
	}
	return end, err
}

// Refusal is a person's refusal of a call, the model told so, told not
// to get the same result another way, and, when note is not empty, why.
// With stop the refusal ends the run (agentturn.Refuse) rather than
// going on to the model; the words are the same either way, so every
// front that refuses through it tells the model the same thing.
func Refusal(callID, note string, stop bool) agentturn.Answer {
	out := deniedOutput
	if note != "" {
		out += " Reason: " + note
	}
	o := openresponses.MarkError(openresponses.NewFunctionCallOutput(callID, out))
	a := agentturn.Output(o)
	if stop {
		a = agentturn.Refuse(o)
	}
	a = a.WithBy(agentpolicy.ByHuman)
	if note != "" {
		// The person's reason is the answer's too, as the record
		// keeps it.
		a = a.WithReason(note)
	}
	return a
}

// retired reports whether name is a removed tool's: one an extension
// declares (extension.Extension.Retired) and the session has no tool for
// today, in the kit or held back by a deferred server. A call of one is
// answered as an unknown tool's and nobody is asked about it. A tool the
// session lacks for any other reason, an option that leaves it out say,
// is not one: a held call of it is still the person's to decide.
func (s *Session) retired(name string) bool {
	if _, gone := s.retiredNames[name]; !gone || s.Kit == nil {
		return false
	}
	if _, ok := s.Kit.LookupTool(name); ok {
		return false
	}
	_, ok := s.heldTool(name)
	return !ok
}

// retiredRefusal is retired for a call being decided: the policy's
// question about one would be put to a person, though the call can only
// fail, so it is blocked, the model told what agentturn tells it of an
// unknown tool. A call that resolved to a tool is left alone.
func (s *Session) retiredRefusal(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if info.Call == nil || info.Tool != nil || !s.retired(info.Call.Name) {
		return nil, nil
	}
	return &agentturn.ToolDecision{Action: agentturn.Block, Reason: unknownTool(info.Call.Name), By: agentpolicy.ByPolicy}, nil
}

// unknownTool is agentturn's words for a call no tool has the name of,
// which its output gives after "Error: ".
func unknownTool(name string) string { return fmt.Sprintf("unknown tool %q", name) }

// HeldPermissions are the calls a stopped session left held for
// approval that wait on a person, as PermissionsOf reads them from a
// run's end: after a restart, each with the question and the part of
// the call the restored decision is about, and not the calls held only
// beside another's question, which Resume releases. A call of a removed
// tool (extension.Extension.Retired) is not among them either: there is
// nothing to approve, and Resume answers it. A call whose decision did
// not survive is asked about as held when the session stopped.
func HeldPermissions(c agentturn.Control) []Permission {
	st := c.State()
	end := &agentturn.RunEnd{RunID: st.RunID, Reason: agentturn.ReasonInputRequired}
	gone, _ := c.(interface{ retired(string) bool })
	for _, p := range st.Pending {
		if held(p) && (gone == nil || !gone.retired(p.Call.Name)) {
			end.Pending = append(end.Pending, p)
		}
	}
	perms := PermissionsOf(c, end)
	for i := range perms {
		if perms[i].Reason == "" {
			perms[i].Reason = heldReason
		}
	}
	return perms
}

// heldReason is the question about a held call whose decision says
// nothing of why.
const heldReason = "held for approval when the session stopped"

// PermissionsOf are the calls a run that ended for input left for a
// person: the Session's own Permissions when c is one, and otherwise
// (a control behind a wire) the pending calls whose decision was not
// only held beside another's question, with the decision's question and
// the part of the call it is about.
func PermissionsOf(c agentturn.Control, end *agentturn.RunEnd) []Permission {
	if p, ok := c.(interface {
		Permissions(*agentturn.RunEnd) []Permission
	}); ok {
		return p.Permissions(end)
	}
	if end == nil || end.Reason != agentturn.ReasonInputRequired {
		return nil
	}
	var out []Permission
	for _, p := range end.Pending {
		if p.Call == nil {
			continue
		}
		perm := Permission{Call: p.Call}
		if d := p.Decision; d != nil {
			if d.Held {
				continue
			}
			perm.Reason = about(d.Reason, d.Subject)
		}
		out = append(out, perm)
	}
	return out
}

// Unstamped is the arguments of a call of the tool name as the model
// made them, for a front that shows the call (ACP's tool_call): without
// the stamp a tool's facts claim added for the run.
func (s *Session) Unstamped(name string, args json.RawMessage) json.RawMessage {
	return s.unstamped(name, args)
}

// unstamped is args without the stamp a facts claim added for the run
// of the tool name, for the person. The standard set's tools are
// workspace-mcp's, which stamp in tools.StampField, so that is the one
// field taken out, and only for them. Another tool's stamp argument is
// the model's own and stays. args is returned as it is when it holds no
// stamp or is not an object.
func (s *Session) unstamped(name string, args json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return args
	}
	var fields []string
	if s.standard(name) {
		fields = []string{wstools.StampField}
	}
	changed := false
	for _, f := range fields {
		if _, ok := m[f]; ok {
			delete(m, f)
			changed = true
		}
	}
	if !changed {
		return args
	}
	out, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return out
}

// standard reports whether the session binds the tool name from the
// standard set (toolset.StandardID).
func (s *Session) standard(name string) bool {
	if s.set == nil {
		return false
	}
	b, ok := s.set.ByName(name)
	return ok && b.Set == toolset.StandardID
}
