package dax

// The grant the terminal client offers with a question a made agent's call
// puts (f), and what dax makes of it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// offering is a session that offers offer for any question, and records
// what is granted.
type offering struct {
	offer  agent.GrantOffer
	refuse error
	did    *[]string
}

func (o *offering) QuestionOffer(context.Context, agentturn.Question) agent.GrantOffer {
	return o.offer
}

func (o *offering) GrantQuestion(_ context.Context, q agentturn.Question, rule string) error {
	*o.did = append(*o.did, "grant "+q.ID+" "+rule)
	return o.refuse
}

// A Reply's grant is made before its answer, and only as it was shown: a
// question is answered whatever becomes of the grant, nothing else than
// what was read is ever granted, and the answer is handed on with no grant
// left on it.
func TestAQuestionsGrantIsWhatWasShown(t *testing.T) {
	t.Parallel()
	shown := agent.GrantOffer{Rule: "Read(pass:app)", Words: `reading files named "secret" in app/`}
	reply := func(edit ...func(*client.Reply)) client.Reply {
		r := client.Reply{ID: "q1", Answer: agenttool.Answer{Action: agenttool.ActionAccept}, Grant: client.GrantSession, Rule: shown.Rule}
		for _, e := range edit {
			e(&r)
		}
		return r
	}
	granted := []string{"grant q1 Read(pass:app)", "reply q1"}
	once := []string{"reply q1"}
	for _, c := range []struct {
		name   string
		reply  client.Reply
		then   func(*offering) // after the panel was shown the offer
		did    []string
		failed bool
		refuse error // what the answer's own way returns
	}{
		{name: "as shown", reply: reply(), did: granted},
		{name: "once", reply: reply(func(r *client.Reply) { r.Grant, r.Rule = client.GrantOnce, "" }), did: once},
		{name: "a refusal", reply: reply(func(r *client.Reply) { r.Answer.Action = agenttool.ActionDecline }), did: once},
		{name: "no longer offered", reply: reply(), then: func(o *offering) { o.offer = agent.GrantOffer{} }, did: once, failed: true},
		{name: "another offered", reply: reply(), then: func(o *offering) {
			o.offer = agent.GrantOffer{Rule: "Read(pass:.)", Words: `reading files named "secret" in ./`}
		}, did: once, failed: true},
		{name: "the same words, another rule", reply: reply(), then: func(o *offering) { o.offer.Rule = "Read" }, did: once, failed: true},
		{name: "the same rule, other words", reply: reply(), then: func(o *offering) { o.offer.Words += " and more" }, did: once, failed: true},
		{name: "not what was shown", reply: reply(func(r *client.Reply) { r.Rule = "Read" }), did: once, failed: true},
		{name: "a question shown no offer", reply: reply(func(r *client.Reply) { r.ID = "q2" }), did: []string{"reply q2"}, failed: true},
		{name: "kept beyond the session", reply: reply(func(r *client.Reply) { r.Grant = client.GrantSaved }), did: once, failed: true},
		{name: "the grant refused", reply: reply(), then: func(o *offering) { o.refuse = errors.New("no") }, did: granted, failed: true},
		// The question stays open: nothing here says it was answered.
		{name: "neither given", reply: reply(), then: func(o *offering) { o.refuse = errors.New("no") }, did: granted, refuse: agentturn.ErrRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			var did []string
			s := &offering{offer: shown, did: &did}
			o := &questionOffers{g: s}
			if got := o.offer(t.Context(), agentturn.Question{ID: "q1"}); got != (client.GrantOffer{Rule: shown.Rule, Label: shown.Words}) {
				t.Fatalf("the panel is offered %+v", got)
			}
			if c.then != nil {
				c.then(s)
			}
			err := o.granting(func(_ context.Context, in client.Intent) error {
				r := in.(client.Reply)
				if r.Grant != client.GrantOnce || r.Rule != "" {
					t.Errorf("handed on with the grant %q %q", r.Grant, r.Rule)
				}
				did = append(did, "reply "+r.ID)
				return c.refuse
			})(t.Context(), c.reply)
			if !slices.Equal(did, c.did) {
				t.Errorf("did %q, want %q", did, c.did)
			}
			switch {
			case c.refuse != nil:
				if err != c.refuse || errors.Is(err, client.ErrNoGrant) {
					t.Errorf("error %v, want the refusal alone", err)
				}
			case c.failed:
				if !errors.Is(err, client.ErrNoGrant) || !strings.HasPrefix(err.Error(), "allowed this once, and nothing more was granted: ") {
					t.Errorf("error %v", err)
				}
			case err != nil:
				t.Errorf("error %v", err)
			}
		})
	}
}

// A question that goes away unanswered leaves its offer behind, so what is
// kept is bounded, and the last shown can still be granted.
func TestTheOffersShownAreBounded(t *testing.T) {
	t.Parallel()
	var did []string
	o := &questionOffers{g: &offering{offer: agent.GrantOffer{Rule: "bash"}, did: &did}}
	last := ""
	for i := range 3*maxShown + 1 {
		last = fmt.Sprint("q", i)
		o.offer(t.Context(), agentturn.Question{ID: last})
		if len(o.shown) > maxShown {
			t.Fatalf("%d offers kept after %d questions", len(o.shown), i+1)
		}
	}
	err := o.granting(func(context.Context, client.Intent) error { return nil })(t.Context(),
		client.Reply{ID: last, Answer: agenttool.Answer{Action: agenttool.ActionAccept}, Grant: client.GrantSession, Rule: "bash"})
	if want := []string{"grant " + last + " bash"}; err != nil || !slices.Equal(did, want) {
		t.Errorf("did %q, %v; want %q", did, err, want)
	}
}

// sent is a model whose calls are spelled by the last message an agent was
// sent: the main agent's by its word, a made agent's "read <path>". It says
// "done" once it has made them, and keeps what its calls returned.
type sent struct {
	main map[string][][2]string
	mu   sync.Mutex
	saw  []string
}

func (m *sent) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	said, made := "", 0
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			// What the session says itself is no message of anyone's.
			if v.Role == openresponses.RoleUser && !strings.HasPrefix(v.Text(), "[") && !strings.Contains(v.Text(), "<<<delivered-data") {
				said, made = v.Text(), 0
			}
		case *openresponses.FunctionCall:
			made++
		case *openresponses.FunctionCallOutput:
			m.mu.Lock()
			m.saw = append(m.saw, v.Output.Text)
			m.mu.Unlock()
		}
	}
	calls := m.main[said]
	if path, ok := strings.CutPrefix(said, "read "); ok {
		calls = [][2]string{{"read", fmt.Sprintf(`{"path":%q}`, path)}}
	}
	if made < len(calls) {
		em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
		call, err := em.FunctionCall("", calls[made][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(calls[made][1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	return (&steps{}).CreateStream(context.Background(), openresponses.Request{Model: req.Model}, sink)
}

func (m *sent) has(sub string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.saw, func(s string) bool { return strings.Contains(s, sub) })
}

// f on a made agent's question lets its folder through for the session: the
// read runs, another made agent's read there is not asked about, and a .env
// there is.
func TestTheTUIGrantsAFolderOnAMadeAgentsQuestion(t *testing.T) {
	t.Parallel()
	made := func(name, path string) [][2]string {
		create, _ := json.Marshal(map[string]any{"name": name, "description": "reads"})
		send, _ := json.Marshal(map[string]any{"agent": name, "input": "read " + path})
		return [][2]string{{"agent_create", string(create)}, {"agent_send", string(send)}}
	}
	m := &sent{main: map[string][][2]string{
		"first":  made("scout", "app/cfg/a-secret.txt"),
		"second": made("later", "app/cfg/b-secret.txt"),
		"third":  made("third", "app/cfg/.env"),
	}}
	r := startTUI(t, &steps{}, policy.Rules{}, func(o *agent.Options) { o.Streamer = m })
	for name, body := range map[string]string{"a-secret.txt": "alpha", "b-secret.txt": "bravo", ".env": "K=kilo"} {
		p := filepath.Join(r.dir, "app", "cfg", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(what string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for !m.has(what) {
			if time.Now().After(deadline) {
				t.Fatalf("%q never read; output:\n%q", what, r.out.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
		waitAnswered(t, r.sess)
	}

	r.type_("first\r")
	r.waitAsked(`allow, and reading files named "secret"`)
	if m.has("alpha") {
		t.Fatal("read before the answer")
	}
	r.type_("f")
	read("alpha")
	if strings.Contains(ansi.Strip(r.out.String()), "nothing more was granted") {
		t.Errorf("the grant was refused:\n%q", r.out.String())
	}

	mark := r.mark()
	r.type_("second\r")
	read("bravo")
	if strings.Contains(ansi.Strip(r.out.String()[mark:]), "Question (") {
		t.Errorf("asked again:\n%q", r.out.String()[mark:])
	}
	// The Reply went on with no grant left on it: client.Direct said
	// nothing of one.
	if strings.Contains(ansi.Strip(r.out.String()), "no grant was made") {
		t.Errorf("an error line after f:\n%q", r.out.String())
	}

	mark = r.mark()
	r.type_("third\r")
	r.waitOutputSince(mark, "Question (")
	settle()
	if strings.Contains(ansi.Strip(r.out.String()[mark:]), "allow, and") {
		t.Errorf("a grant offered for a .env:\n%q", r.out.String()[mark:])
	}
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("\r")
	waitAnswered(t, r.sess)
	if m.has("kilo") {
		t.Error("the .env was read")
	}
	r.quit()
}
