//go:build unix

package box

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestReadFetchFilesRefuseAFIFO checks that a FIFO where the download's result
// or output is refused without blocking: a read of it would wait for a writer
// that never comes, and the daemon would wait with it.
func TestReadFetchFilesRefuseAFIFO(t *testing.T) {
	cases := []struct {
		name string
		file string
		read func(out string) error
	}{
		{"the result", fetchResultName, func(out string) error { _, err := readFetchResult(out); return err }},
		{"the output", fetchOutputName, func(out string) error { _, err := readFetchOutput(out); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			if err := syscall.Mkfifo(filepath.Join(out, tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- tc.read(out) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "not a regular file") {
					t.Errorf("error = %v, want the FIFO refused", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("reading the FIFO blocked")
			}
		})
	}
}
