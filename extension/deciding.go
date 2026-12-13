package extension

import "context"

// decidingKey is the context key of the call being decided.
type decidingKey struct{}

// WithDecidingCall is ctx marked with the call the session is deciding:
// its run and the model's id for the call. The session marks every
// reading it makes while it decides a call, the policy's subjects, the
// hooks' rewrite and the decision about that rewrite, so a tool whose
// facts claim does work of its own (box_fetch prepares a fetch) can give
// every reading of one call the same answer, however long the readings
// between take.
func WithDecidingCall(ctx context.Context, run, call string) context.Context {
	if call == "" {
		return ctx
	}
	return context.WithValue(ctx, decidingKey{}, run+"\x00"+call)
}

// DecidingCall is the call ctx was marked with by WithDecidingCall, as
// one key, and whether it was marked.
func DecidingCall(ctx context.Context) (string, bool) {
	k, ok := ctx.Value(decidingKey{}).(string)
	return k, ok
}
