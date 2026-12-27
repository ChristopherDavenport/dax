//go:build oldroute

package a2a_test

// A created peer's parity with a sub-agent: its calls count toward the
// session's limits, a failed model request is retried, and an abort of
// the run that sent it a message stops the peer's run.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// parityScript is the model of both sides: the main agent calls
// peer_create and peer_send in order and then answers "done". The peer
// does what peer says of its n-th request (counted from 1).
type parityScript struct {
	peer func(ctx context.Context, n int, em *openresponses.Emitter, resp *openresponses.Response) error

	// hold has the main agent's turn go on after its calls until it is cut.
	hold bool

	peerCalls atomic.Int64
}

func (s *parityScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	resp := openresponses.NewResponse(req)
	if strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		n := int(s.peerCalls.Add(1))
		return s.peer(ctx, n, openresponses.NewEmitter(sink, resp), resp)
	}
	em := openresponses.NewEmitter(sink, resp)
	outs := 0
	for _, it := range sentInput(req) {
		if _, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs++
		}
	}
	calls := [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"work"}`}}
	if outs >= len(calls) {
		if s.hold {
			<-ctx.Done()
			return ctx.Err()
		}
		return say(em, "done")
	}
	c, err := em.FunctionCall("", calls[outs][0])
	if err != nil {
		return err
	}
	if err := c.Arguments(calls[outs][1]); err != nil {
		return err
	}
	if err := c.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func paritySession(t *testing.T, model *parityScript, set func(*agent.Options)) *agent.Session {
	t.Helper()
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	if set != nil {
		set(&o)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// A created peer's model calls are the session's spend: a peer that
// never finishes is stopped by the token limit and by the cost limit,
// as a sub-agent is (agent's TestASubagentsCallsCountTowardTheLimit).
func TestACreatedPeersCallsCountTowardTheSessionsLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*agent.Options)
	}{
		{"tokens", func(o *agent.Options) { o.MaxTokens = 4500 }},
		{"cost", func(o *agent.Options) {
			o.MaxCost = 4.5
			o.Price = func(_ string, u openresponses.Usage) (float64, bool) { return float64(u.InputTokens) / 1000, true }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &parityScript{peer: func(_ context.Context, _ int, em *openresponses.Emitter, resp *openresponses.Response) error {
				resp.Usage = &openresponses.Usage{InputTokens: 1000, OutputTokens: 1, TotalTokens: 1001}
				c, err := em.FunctionCall("", "ls")
				if err != nil {
					return err
				}
				if err := c.Arguments(`{}`); err != nil {
					return err
				}
				if err := c.Close(); err != nil {
					return err
				}
				return em.Complete()
			}}
			sess := paritySession(t, model, tc.set)
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			got := transcriptOutputs(sess)
			n := model.peerCalls.Load()
			t.Logf("the run ended %s (%s): %v; the peer made %d requests; outputs %.300q", end.Reason, end.Cause, end.Err, n, got)
			if n < 3 || n > 6 {
				t.Errorf("the peer made %d model requests, want about five of the limit's 4500 tokens at 1000 each", n)
			}
			if len(got) != 2 || !strings.Contains(got[1], "guard refused") {
				t.Errorf("the message came to %q, want the peer stopped by the limit's guard", got)
			}
		})
	}
}

// A model request of a created peer that fails in a way worth another
// attempt is tried again, and the call returns the answer; one that is
// final is not tried again, and the call reports it.
func TestACreatedPeersFailedModelRequestIsRetried(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		want     string
		requests int64
	}{
		{"retryable", io.ErrUnexpectedEOF, "answered after a retry", 2},
		{"final", &openresponses.Error{StatusCode: 400, Message: "bad request"}, "bad request", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &parityScript{peer: func(_ context.Context, n int, em *openresponses.Emitter, _ *openresponses.Response) error {
				if n == 1 {
					return tc.err
				}
				return say(em, "answered after a retry")
			}}
			sess := paritySession(t, model, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			out := outputs(end)
			t.Logf("outputs %q", out)
			if len(out) != 2 || !strings.Contains(out[1], tc.want) {
				t.Errorf("peer_send's output = %q, want %q in it", out, tc.want)
			}
			if got := model.peerCalls.Load(); got != tc.requests {
				t.Errorf("the peer made %d model requests, want %d", got, tc.requests)
			}
		})
	}
}

// An abort of the run that sent a created peer a message stops the peer's
// run: its model request is cancelled, and the main agent's run ends.
func TestAnAbortStopsThePeersRun(t *testing.T) {
	var mu sync.Mutex
	started := make(chan struct{})
	cancelled := make(chan error, 1)
	model := &parityScript{hold: true, peer: func(ctx context.Context, n int, em *openresponses.Emitter, _ *openresponses.Response) error {
		mu.Lock()
		first := n == 1
		mu.Unlock()
		if !first {
			return say(em, "answered again")
		}
		close(started)
		select {
		case <-ctx.Done():
			cancelled <- context.Cause(ctx)
			return ctx.Err()
		case <-time.After(30 * time.Second):
			cancelled <- errors.New("never cancelled")
			return say(em, "too late")
		}
	}}
	sess := paritySession(t, model, func(o *agent.Options) { o.Streamer = model }) // it holds its run open itself
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	type result struct {
		end *agentturn.RunEnd
		err error
	}
	done := make(chan result, 1)
	go func() {
		end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go"))
		done <- result{end, err}
	}()
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the peer's model was never asked")
	}
	abortedAt := time.Now()
	sess.Abort()
	select {
	case cause := <-cancelled:
		t.Logf("the peer's request was cancelled %v after the abort: %v", time.Since(abortedAt).Round(time.Millisecond), cause)
		if cause != nil && cause.Error() == "never cancelled" {
			t.Errorf("the abort did not cancel the peer's request")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the peer's request was not cancelled within 10s of the abort")
	}
	select {
	case r := <-done:
		t.Logf("the main agent's run ended: %+v, %v", r.end.Reason, r.err)
		if r.end.Reason != agentturn.ReasonAborted {
			t.Errorf("the main agent's run ended %s, want aborted", r.end.Reason)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the main agent's run did not end within 10s of the abort")
	}
}
