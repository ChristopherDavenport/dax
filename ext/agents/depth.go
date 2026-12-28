package agents

import (
	"context"
	"fmt"

	"github.com/ChristopherDavenport/agentkit"
)

// depthKey carries how many levels of side units below the main agent's a
// context's runs are: 0, or absent, in the main agent's own run.
type depthKey struct{}

// grantKey carries, on the context of a call that builds a created
// peer's own peer, what the creating conversation has, an
// agentkit.Definition: it hands on no more. A call with none on its
// context is the main agent's, whose tools are its own.
type grantKey struct{}

// Holding is ctx as a call made by a conversation that has only what maker
// names, the definition of its agent as it was narrowed, and whose runs are
// level side units below the main agent's: what Define and the depth check
// (Deeper) read of it, in place of anything ctx carries. dax-a2a puts it on
// every call that builds a created peer's own peer, or counts its level, since
// those follow from what the creating conversation holds and not from the call
// that happens to build it: the send that builds a recorded peer again is one.
func Holding(ctx context.Context, maker agentkit.Definition, level int) context.Context {
	return context.WithValue(context.WithValue(ctx, grantKey{}, maker), depthKey{}, level)
}

// Deeper refuses a call of name made by a conversation that may start no
// side unit of its own, one more than max levels below the ones the main
// agent starts (extension.Env.SubagentDepth): the check an agent_create
// makes.
func Deeper(ctx context.Context, name string, max int) error {
	if level, _ := ctx.Value(depthKey{}).(int); level > max {
		return fmt.Errorf("%s: sub-agents nest at most %d deep below the ones the main agent starts (max_subagent_depth); do this part yourself", name, max)
	}
	return nil
}
