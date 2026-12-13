package box

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// TestRunFetchPlanBackgroundProcessDoesNotHoldTheDownload: a command that
// leaves a process holding its output does not hold the download until that
// process ends. The command exited 0, so it counts as run, and the next
// command still runs.
func TestRunFetchPlanBackgroundProcessDoesNotHoldTheDownload(t *testing.T) {
	saved := fetchWaitDelay
	fetchWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { fetchWaitDelay = saved })

	var out bytes.Buffer
	p := FetchPlan{
		Dir: t.TempDir(),
		Commands: [][]string{
			{"sh", "-c", "sleep 60 & echo started"},
			{"sh", "-c", "echo next"},
		},
	}
	start := time.Now()
	res, err := RunFetchPlan(context.Background(), p, &out, &out)
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Errorf("the plan took %v; a background process held it", elapsed)
	}
	if err != nil {
		t.Fatalf("RunFetchPlan: %v", err)
	}
	if res.Ran != 2 || res.Failed != "" {
		t.Errorf("result = %+v, want both commands run", res)
	}
	if !strings.Contains(out.String(), "started") || !strings.Contains(out.String(), "next") {
		t.Errorf("output = %q, want both commands' output", out.String())
	}
}
