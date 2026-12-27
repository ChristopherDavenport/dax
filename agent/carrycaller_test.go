package agent

import (
	"context"
	"testing"
)

// CarryCaller carries who a caller is and nothing else of the context it
// reads, and carries nothing for the person's.
func TestCarryCallerCarriesWhoAndNothingElse(t *testing.T) {
	t.Parallel()
	type other struct{}
	e := &sessionEnv{}
	from := context.WithValue(context.WithValue(context.Background(), peerKey{}, "alice (session s1)"), other{}, "transcript")
	to := e.CarryCaller(from, context.Background())
	if who, ok := e.Caller(to); !ok || who != "alice (session s1)" {
		t.Errorf("the carried context's caller = %q, %v", who, ok)
	}
	if to.Value(other{}) != nil {
		t.Error("CarryCaller carried more than who the caller is")
	}
	person := e.CarryCaller(context.WithValue(context.Background(), other{}, 1), context.Background())
	if _, ok := e.Caller(person); ok {
		t.Error("a context of the person's was carried as a caller's")
	}
	// A caller's identity is not lost by carrying onto a context that has one.
	again := e.CarryCaller(from, context.WithValue(context.Background(), peerKey{}, "bob (session s2)"))
	if who, _ := e.Caller(again); who != "alice (session s1)" {
		t.Errorf("the carried caller = %q, want the creator's", who)
	}
}
