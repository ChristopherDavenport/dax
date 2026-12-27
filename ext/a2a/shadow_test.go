package a2a_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/policy"
)

// judged is a session's model whose shadow judge allows what it is asked about.
type judged struct {
	openresponses.Streamer
	asked *atomic.Int32
}

const shadowJudge = "judge"

func (j judged) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if req.Model != shadowJudge {
		return j.Streamer.CreateStream(ctx, req, sink)
	}
	j.asked.Add(1)
	return agentSays(req, sink, "A")
}

// inShadow has a session's calls judged, all but those a rule settles, and
// counts what the judge is asked.
func inShadow(t *testing.T, asked *atomic.Int32) func(*agent.Options) {
	root := filepath.Join(t.TempDir(), "judges")
	return func(o *agent.Options) {
		o.Streamer = judged{o.Streamer, asked}
		o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: o.Policy.User}
		o.Extensions = append(o.Extensions, shadow.New(shadow.Options{Root: root, Quick: shadowJudge, Reason: shadowJudge, MaxTokens: 1 << 30, Extensions: o.Extensions}))
	}
}
