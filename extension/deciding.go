package extension

import (
	"context"
	"strconv"
)

// decidingKey is the context key of the call being decided.
type decidingKey struct{}

// WithDecidingCall is ctx marked with the call the session is deciding:
// its run, the turn of the run whose model response made it, and the
// model's id for the call. The turn is part of it because some servers
// number calls per response (functions.read:0), so one run may repeat an
// id. The session marks every
// reading it makes while it decides a call, the policy's subjects, the
// hooks' rewrite and the decision about that rewrite, so a tool whose
// facts claim does work of its own (box_fetch prepares a fetch) can give
// every reading of one call the same answer, however long the readings
// between take.
func WithDecidingCall(ctx context.Context, run string, turn int, call string) context.Context {
	if call == "" {
		return ctx
	}
	return context.WithValue(ctx, decidingKey{}, run+"\x00"+strconv.Itoa(turn)+"\x00"+call)
}

// DecidingCall is the call ctx was marked with by WithDecidingCall, as
// one key, and whether it was marked.
func DecidingCall(ctx context.Context) (string, bool) {
	k, ok := ctx.Value(decidingKey{}).(string)
	return k, ok
}
