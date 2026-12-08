// Package taskref is a round 12 prototype stand-in for a parameter the
// agenttool sketch lacks: TaskResumer.ResumeTask takes a task id only,
// and a local task's work (a process group) cannot be found again from
// a random id. The started agenttool.Background record carries the
// producer's opaque ref (Record.Ref below), and the harness hands it
// back to the producer on resume through the context, here, until the
// RFC gives ResumeTask a ref argument.
package taskref

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agenttool"
)

// Record is agenttool.Background with the field the prototype proposes:
// Ref, what the producer needs to find its work again after the process
// that ran it ended, opaque to everyone but the producer. Same
// namespace, so a reader of agenttool.Background ignores Ref.
type Record struct {
	agenttool.Background
	Ref json.RawMessage `json:"ref,omitempty"`
}

// RecordNS implements agenttool.Recordable.
func (Record) RecordNS() string { return agenttool.BackgroundNS }

type refKey struct{}

// With returns ctx carrying the ref the started record held.
func With(ctx context.Context, ref json.RawMessage) context.Context {
	return context.WithValue(ctx, refKey{}, ref)
}

// From returns the ref on ctx, if any.
func From(ctx context.Context) (json.RawMessage, bool) {
	r, ok := ctx.Value(refKey{}).(json.RawMessage)
	return r, ok && len(r) > 0
}
