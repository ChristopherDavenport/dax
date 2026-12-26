// Package askedby says who asks a question: the tool whose call it was asked
// in, and the created peer running that call, if one. A created peer's
// question for the person goes up through its creators' elicitors, whose
// contexts name neither.
package askedby

import (
	"context"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// Source is who asks.
type Source struct{ Tool, Peer string }

type key struct{}

// With returns ctx saying its question is from.
func With(ctx context.Context, from Source) context.Context {
	return context.WithValue(ctx, key{}, from)
}

// From is who asks under ctx: what With put there, else the tool of the call
// ctx is, or of the held task whose question it is.
func From(ctx context.Context) Source {
	if s, ok := ctx.Value(key{}).(Source); ok {
		return s
	}
	if q, ok := agentturn.TaskQuestionFrom(ctx); ok {
		return Source{Tool: q.Tool}
	}
	call, ok := agenttool.CallFrom(ctx)
	if t, found := agentturn.TranscriptFromContext(ctx); ok && found {
		for _, it := range t {
			if fc, ok := it.(*openresponses.FunctionCall); ok && fc.CallID == call.ID {
				return Source{Tool: fc.Name}
			}
		}
	}
	return Source{}
}
