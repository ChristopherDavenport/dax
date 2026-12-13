package extension

import (
	"context"
	"testing"
)

// The deciding call is the run and the call as one key, and a context
// marked with no call is not marked.
func TestDecidingCall(t *testing.T) {
	tests := []struct {
		name      string
		run, call string
		turn      int
		want      string
		ok        bool
	}{
		{"marked", "r1", "c1", 2, "r1\x002\x00c1", true},
		{"no run", "", "c1", 0, "\x000\x00c1", true},
		{"no call", "r1", "", 1, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := DecidingCall(WithDecidingCall(context.Background(), tt.run, tt.turn, tt.call))
			if got != tt.want || ok != tt.ok {
				t.Errorf("DecidingCall = %q, %t; want %q, %t", got, ok, tt.want, tt.ok)
			}
		})
	}
}
