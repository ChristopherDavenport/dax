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
	"sync"
	"time"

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

// Reaper ends what is left of lost work from the ref its started record
// held, and says what it found and did. host is the resumed session's
// workspace Descriptor().Host. It stands for the RFC's
// TaskResumer.ResumeTask given the started record's ref: the producer
// registers one for the kind it writes, so the harness (package agent)
// names no tool.
type Reaper func(ctx context.Context, ref json.RawMessage, host string) (string, error)

var (
	mu      sync.Mutex
	reapers = map[string]Reaper{}
)

// Register sets the reaper of work of kind (agenttool.Background.Kind).
func Register(kind string, r Reaper) {
	mu.Lock()
	defer mu.Unlock()
	reapers[kind] = r
}

// ReaperOf is the reaper registered for kind, if any.
func ReaperOf(kind string) (Reaper, bool) {
	mu.Lock()
	defer mu.Unlock()
	r, ok := reapers[kind]
	return r, ok
}

// Start writes the started record of work a call started, with ref
// (nil for none), as agenttool.BackgroundStart does.
func Start(ctx context.Context, kind, id string, ref any) error {
	rec := Record{Background: agenttool.Background{Phase: agenttool.BackgroundStarted, Kind: kind, ID: id, At: time.Now().UTC()}}
	if ref != nil {
		b, err := json.Marshal(ref)
		if err != nil {
			return err
		}
		rec.Ref = b
	}
	return agenttool.WriteRecord(ctx, rec)
}
