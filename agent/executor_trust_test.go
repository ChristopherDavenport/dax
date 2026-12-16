package agent

import (
	"context"
	"strings"
	"testing"
)

// TrustPlace is for an executor the program serves in process: the two
// dialers, which start a command or reach an endpoint, refuse it before they
// connect, and say where it is honoured.
func TestTheDialersRefuseTrustPlace(t *testing.T) {
	ctx := context.Background()
	const want = "TrustPlace is for a server this program serves in process (ConnectExecutor)"
	o := ExecutorOptions{Name: "dax", Version: "test", TrustPlace: true}
	for _, tc := range []struct {
		name string
		dial func() (*Executor, error)
	}{
		{"DialExecutor", func() (*Executor, error) { return DialExecutor(ctx, []string{"true"}, o) }},
		{"DialExecutorURL", func() (*Executor, error) { return DialExecutorURL(ctx, "http://127.0.0.1:1/mcp", o) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex, err := tc.dial()
			if err == nil || !strings.Contains(err.Error(), want) {
				if ex != nil {
					ex.Close()
				}
				t.Fatalf("err = %v, want it to say %q", err, want)
			}
		})
	}
	// ServerFailure is a place this program serves too.
	o = ExecutorOptions{Name: "dax", Version: "test", ServerFailure: func(string) error { return nil }}
	const failure = "ServerFailure is for a server this program serves in process (ConnectExecutor)"
	if _, err := DialExecutor(ctx, []string{"true"}, o); err == nil || !strings.Contains(err.Error(), failure) {
		t.Errorf("DialExecutor: %v", err)
	}
	if _, err := DialExecutorURL(ctx, "http://127.0.0.1:1/mcp", o); err == nil || !strings.Contains(err.Error(), failure) {
		t.Errorf("DialExecutorURL: %v", err)
	}
}
