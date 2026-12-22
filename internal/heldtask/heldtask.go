// Package heldtask marks a question that is a held task's, asked after its
// call returned, where it travels on a context that no longer says so
// (agentturn.TaskQuestionFrom): a created peer's, passed up to its
// caller's elicitor.
package heldtask

import "context"

type key struct{}

// With marks ctx.
func With(ctx context.Context) context.Context { return context.WithValue(ctx, key{}, true) }

// Is reports whether ctx is With's.
func Is(ctx context.Context) bool {
	v, _ := ctx.Value(key{}).(bool)
	return v
}
