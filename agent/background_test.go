package agent

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/extension"
)

// heard is the echo model, keeping each request's instructions.
type heard struct {
	echo.Adapter
	mu   sync.Mutex
	seen []string
}

func (m *heard) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.seen = append(m.seen, req.Instructions)
	m.mu.Unlock()
	return m.Adapter.CreateStream(ctx, req, sink)
}

func (m *heard) last() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen[len(m.seen)-1]
}

// moves is a list of work in motion a test sets.
type moves struct {
	mu    sync.Mutex
	items []extension.Moving
}

func (l *moves) set(items ...extension.Moving) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = items
}

func (l *moves) list() []extension.Moving {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.items)
}

// The background part lists what the extensions say is in motion, at
// the end of every request's instructions: absent when nothing is,
// present while a process and a sub-agent run, the same bytes from one
// request to the next while nothing changes, and gone once they end.
func TestTheModelIsToldWhatItHasRunningEveryRequest(t *testing.T) {
	ctx := context.Background()
	model := &heard{}
	o := options(t, model)
	procs, subs := &moves{}, &moves{}
	o.Extensions = append(slices.Clone(o.Extensions),
		extension.Extension{Name: "procs", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			e.InMotion(procs.list)
			return nil, nil
		}},
		extension.Extension{Name: "subs", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			e.InMotion(subs.list)
			return nil, nil
		}},
	)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const head = "# Background work in motion"
	prompt := func() string {
		t.Helper()
		if _, err := promptOn(ctx, s, "hi", nil); err != nil {
			t.Fatal(err)
		}
		return model.last()
	}

	if instr := prompt(); strings.Contains(instr, head) {
		t.Errorf("idle, the instructions hold the block:\n%s", instr)
	}
	if got := s.InMotion(); got != nil {
		t.Errorf("idle, in motion = %+v", got)
	}

	at := time.Date(2026, 12, 5, 14, 3, 9, 0, time.Local)
	procs.set(extension.Moving{Kind: "process", ID: "1", What: "go test ./...\n  -run X", Started: at, State: "running"})
	subs.set(extension.Moving{Kind: "sub-agent", ID: "explore-2", What: "explore: find " + strings.Repeat("x", 200), Started: at.Add(time.Minute)})
	one := prompt()
	i := strings.Index(one, head)
	if i < 0 {
		t.Fatalf("with work running, no block:\n%s", one)
	}
	block := one[i:]
	for _, want := range []string{
		"- process 1, running, started 14:03:09: \"go test ./... -run X\"",
		"- sub-agent explore-2, running, started 14:04:09: \"explore: find xxx",
		"x…\"",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the block lacks %q:\n%s", want, block)
		}
	}
	if strings.Count(block, "\n- ") != 2 {
		t.Errorf("the block is not the instructions' last part, or lists more than two:\n%s", block)
	}
	if two := prompt(); two != one {
		t.Errorf("nothing changed, yet the instructions did:\n%s\n---\n%s", one, two)
	}

	procs.set()
	subs.set()
	if instr := prompt(); strings.Contains(instr, head) {
		t.Errorf("after the work ended, the instructions hold the block:\n%s", instr)
	}
}
