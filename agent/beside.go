package agent

import (
	"context"
	"slices"
	"sync"

	"github.com/ChristopherDavenport/openresponses"
)

// Spend is what an extension's own model calls took, beside the conversation
// and past its limits (extension.Env's UnmeteredModel).
type Spend struct {
	// Name is the extension's word for itself.
	Name string
	// Requests are those sent, and the tokens what their responses reported,
	// Cached among Input.
	Requests, Input, Cached, Output int
}

// besideTally sums the calls of the unmetered models, by name.
type besideTally struct {
	mu sync.Mutex
	by []Spend // in the order they first asked
}

func (t *besideTally) add(name string, change func(*Spend)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := slices.IndexFunc(t.by, func(s Spend) bool { return s.Name == name })
	if i < 0 {
		i, t.by = len(t.by), append(t.by, Spend{Name: name})
	}
	change(&t.by[i])
}

func (t *besideTally) spent() []Spend {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.by)
}

// besideModel is the session's model as an extension calls it past the limits:
// each call is counted under its name, and none is refused.
type besideModel struct {
	inner openresponses.Streamer
	name  string
	tally *besideTally
}

func (m besideModel) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.tally.add(m.name, func(s *Spend) { s.Requests++ })
	acc := &openresponses.Accumulator{}
	err := m.inner.CreateStream(ctx, req, openresponses.EventSinkFunc(func(ev openresponses.StreamEvent) error {
		acc.Add(ev)
		return sink.Send(ev)
	}))
	if resp := acc.Response(); resp != nil && resp.Usage != nil {
		m.tally.add(m.name, func(s *Spend) {
			s.Input += resp.Usage.InputTokens
			s.Cached += resp.Usage.InputTokensDetails.CachedTokens
			s.Output += resp.Usage.OutputTokens
		})
	}
	return err
}
