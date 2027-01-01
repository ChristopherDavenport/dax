package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// beforeRelease is agentturn's Config.BeforeRelease over eng: a call that
// waited on an answer is decided again when the rules changed meanwhile
// (agentpolicy's Engine.Release), under the grant scopes scoped puts on the
// context, and the engine lets go of it once the resumed run is over. The
// facts of the calls that may run are held in set, as a response's are for its
// decisions. Neither the model nor a caller reads an error, so it is told here.
func beforeRelease(eng *agentpolicy.Engine, set *connect.Set, scoped func(context.Context) context.Context) func(context.Context, *agentturn.RunEnd, []agentturn.Answer) ([]agentturn.Answer, func(*agentturn.RunEnd), error) {
	return func(ctx context.Context, end *agentturn.RunEnd, answers []agentturn.Answer) ([]agentturn.Answer, func(*agentturn.RunEnd), error) {
		ctx = agentturn.ContextWithRunID(scoped(ctx), end.RunID)
		pinned, done := pinPending(ctx, set, end, answers)
		answers, err := eng.Release(pinned, end, answers...)
		done()
		if err != nil {
			fmt.Fprintf(warnings{}, "dax: a call that waited on an answer did not run, since the policy could not decide it: %v\n", err)
			return nil, nil, err
		}
		return answers, func(next *agentturn.RunEnd) { eng.Resumed(ctx, end, answers, next) }, nil
	}
}

// pinPending is set.PinBatch for the calls of end that answers does not refuse.
func pinPending(ctx context.Context, set *connect.Set, end *agentturn.RunEnd, answers []agentturn.Answer) (context.Context, func()) {
	var calls []*openresponses.FunctionCall
	for _, p := range end.Pending {
		if p.Call != nil && !slices.ContainsFunc(answers, func(a agentturn.Answer) bool { return a.CallID == p.Call.CallID && a.Output != nil }) {
			calls = append(calls, p.Call)
		}
	}
	if set == nil || len(calls) == 0 {
		return ctx, func() {}
	}
	// A run of its own to the set: a seeded agent's has no ID yet, and two such
	// batches at once would end each other.
	return set.PinBatch(ctx, agentturn.ToolCallInfo{RunID: openresponses.NewID("release"), Call: calls[0],
		Args: json.RawMessage(calls[0].Arguments), Batch: calls, Index: len(calls) - 1})
}

// errNoEngine is what a sub-agent's call meets when the session has a policy
// and no engine to decide by it, before its kit is made.
var errNoEngine = errors.New("the session's policy is not there to decide the call")

// childRelease is beforeRelease for a sub-agent's calls, which childPolicy
// decides. The engine is read when an answer comes, and a call is let run by
// none that is missing.
func (s *Session) childRelease(eng *atomic.Pointer[agentpolicy.Engine], set *connect.Set) func(context.Context, *agentturn.RunEnd, []agentturn.Answer) ([]agentturn.Answer, func(*agentturn.RunEnd), error) {
	return func(ctx context.Context, end *agentturn.RunEnd, answers []agentturn.Answer) ([]agentturn.Answer, func(*agentturn.RunEnd), error) {
		e := eng.Load()
		if e == nil {
			fmt.Fprintf(warnings{}, "dax: a sub-agent's call did not run: %v\n", errNoEngine)
			return nil, nil, errNoEngine
		}
		return beforeRelease(e, set, func(ctx context.Context) context.Context {
			s.ownGrantsHeld(ctx)
			s.passesHeld(ctx)
			if _, peer := ctx.Value(peerKey{}).(string); peer || s.Kit == nil {
				return ctx
			}
			return agentpolicy.ContextWithInheritedScope(ctx, s.Kit.GrantScope(context.Background()))
		})(ctx, end, answers)
	}
}
