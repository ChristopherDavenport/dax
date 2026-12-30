package dax

import (
	"errors"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
)

// A library that logs while a front has the screen, a2a-go of a cancelled task
// or net/http of a handshake, does not write under it: its line is held where
// dax's own warnings are, and what is below a warning is dropped.
// Serial: it takes the process's loggers and warnings.
func TestWhatALibraryLogsIsHeldWithDaxsWarnings(t *testing.T) {
	old := log.Writer()
	t.Cleanup(func() { log.SetOutput(old); slog.SetLogLoggerLevel(slog.LevelInfo) })
	library := slog.Default() // a2a-go takes it as a handler is made
	stderr, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	log.SetOutput(stderr) // in place of the terminal

	holdLogs()
	var held syncBuf
	restore := agent.CaptureWarnings(&held)
	library.Info("task moved to failed state", "cause", errors.New("cancelled"))
	library.Error("failed to write an event\x1b[2J", "error", errors.New("broken pipe"))
	log.Print("http: TLS handshake error")
	restore()

	got := held.String()
	for _, want := range []string{"dax: ", "failed to write an event", "broken pipe", "TLS handshake"} {
		if !strings.Contains(got, want) {
			t.Errorf("held %q, want %q in it", got, want)
		}
	}
	if strings.Contains(got, "task moved") || strings.Contains(got, "\x1b") {
		t.Errorf("held %q, want no line below a warning and no escape", got)
	}
	if b, _ := os.ReadFile(stderr.Name()); len(b) > 0 {
		t.Errorf("written to the terminal: %q", b)
	}
}
