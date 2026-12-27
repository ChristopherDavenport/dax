package dax

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
)

// The key command's standard error goes to dax's warnings, cleaned, each
// line starting "key command: ", never raw to the terminal.
// Serial: it takes the process's warnings.
func TestAKeyCommandsStderrIsLabelledInTheWarnings(t *testing.T) {
	var held strings.Builder
	t.Cleanup(agent.CaptureWarnings(&held))
	w := keyEcho()
	fmt.Fprint(w, "visit https://x\r\x1b[2Jthen press enter\nPassword: ")
	fmt.Fprint(agent.Warnings(), "dax: another note\n")
	const want = "key command: visit https://x[2Jthen press enter\nkey command: Password: \ndax: another note\n"
	if got := held.String(); got != want {
		t.Errorf("held %q, want %q", got, want)
	}
}
