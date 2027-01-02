package agent

// A reply of the model's cut off part way, after calls it had asked for.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/cutcall"
)

// cutReply completes two calls in its first reply and then fails, or, with hang
// set, closes it and goes on until the request is given up. Every later reply is
// "done", and it keeps what the last request held.
type cutReply struct {
	hang chan struct{}

	mu    sync.Mutex
	asked int
	read  []string
}

func (m *cutReply) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var read []string
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			switch {
			case v.Role == openresponses.RoleUser && !noPrompt(v.Text()):
				read = append(read, v.Text())
			case v.Role == openresponses.RoleDeveloper && strings.HasPrefix(v.Text(), "The response that made these calls was cut off"):
				read = append(read, "note")
			}
		case *openresponses.FunctionCall:
			read = append(read, "call")
		case *openresponses.FunctionCallOutput:
			read = append(read, v.Output.Text)
		}
	}
	m.mu.Lock()
	m.asked++
	first := m.asked == 1
	m.read = read
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if !first {
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text("done"); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	for range 2 {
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
	}
	if m.hang == nil {
		return &openresponses.Error{StatusCode: 400, Message: "the stream broke"}
	}
	// Opening one more item returns once the calls before it have been
	// taken: events are delivered one at a time.
	if _, err := em.FunctionCall("", "ls"); err != nil {
		return err
	}
	close(m.hang)
	<-ctx.Done()
	return ctx.Err()
}

// The model reads, after the outputs of the calls of a reply that was cut off,
// that it may have asked for more, once: at the next message, whether the reply
// failed in this process or dax was killed in it, and at those after it. The
// outputs dax gives the calls (internal/cutcall) are the ones of a call that did
// not run.
func TestTheModelHearsThatItsReplyWasCut(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ resume, killed bool }{
		"in this process": {},
		"after a resume":  {resume: true},
		"dax was killed":  {resume: true, killed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			model := &cutReply{}
			if tc.killed {
				model.hang = make(chan struct{})
			}
			o := options(t, model)
			s, err := New(ctx, o)
			must(t, err)
			defer func() { _ = s.Close() }()
			left := filepath.Join(t.TempDir(), "sessions")
			if tc.killed {
				run, stop := context.WithCancel(ctx)
				ended := make(chan struct{})
				go func() {
					defer close(ended)
					_, _ = promptOn(run, s, "one", nil)
				}()
				select {
				case <-model.hang:
				case <-ctx.Done():
					t.Fatal("no reply")
				}
				// What a process killed here leaves.
				must(t, os.CopyFS(left, os.DirFS(o.Root)))
				stop()
				<-ended
				o.Root = left
			} else if _, err := promptOn(ctx, s, "one", nil); err == nil {
				t.Fatal("the run ran to its end, so nothing is tested")
			}
			want := []string{"one", "call", "call", cutcall.NeverRan, cutcall.NeverRan, "note"}
			for i, say := range []string{"two", "three"} {
				// The second message is after a resume too, where there is one.
				if tc.resume {
					id := s.ID()
					must(t, s.Close())
					s, err = Resume(ctx, o, id)
					must(t, err)
				}
				_, err := promptOn(ctx, s, say, nil)
				must(t, err)
				want = append(want, say)
				model.mu.Lock()
				got := slices.Clone(model.read)
				model.mu.Unlock()
				if !slices.Equal(got, want) {
					t.Errorf("message %d: the model read %q, want %q", i+2, got, want)
				}
			}
		})
	}
}
