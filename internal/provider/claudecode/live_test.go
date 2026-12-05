package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// TestLiveDivergence runs the real CLI on its own login, so it spends
// the subscription: it runs only with CLAUDECODE_LIVE set to a
// directory for the provider's files. It shows what a fork and a head
// move cost: three turns, then a request that continues from the
// second turn under another session (a fork) and one that continues
// from the first under the same (a head moved back), each with the
// usage of its first request.
func TestLiveDivergence(t *testing.T) {
	dir := os.Getenv("CLAUDECODE_LIVE")
	if dir == "" {
		t.Skip("CLAUDECODE_LIVE is not set")
	}
	model := os.Getenv("CLAUDECODE_LIVE_MODEL")
	if model == "" {
		model = "haiku"
	}
	m, err := New(Options{Command: []string{"claude"}, Dir: dir, Logf: func(f string, a ...any) { t.Logf(f, a...) }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var doc strings.Builder
	for i := range 700 {
		fmt.Fprintf(&doc, "Entry %d: lot %d holds %d crates of part %c%d. ", i, i*7%113, i*13%97, 'A'+rune(i%26), i*31%1000)
	}
	turn := func(key string, input openresponses.Items) openresponses.Items {
		t.Helper()
		ctx, cancel := context.WithTimeout(session.ContextWithSessionID(context.Background(), key), 3*time.Minute)
		defer cancel()
		req := openresponses.Request{Model: model, Instructions: "You are a terse test assistant. Answer in one short line.", Input: input}
		resp, err := openresponses.CollectStream(ctx, m, req)
		if err != nil {
			t.Fatalf("CreateStream: %v", err)
		}
		u, _ := json.Marshal(resp.Usage)
		t.Logf("%s | %v | usage %s | %q", key, types(resp.Output), u, text(resp))
		return append(slices.Clone(input), resp.Output...)
	}
	h1 := turn("main", openresponses.Items{openresponses.UserText("A stock list follows.\n" + doc.String() + "\nRemember: alpha is 11. Reply ok.")})
	h2 := turn("main", append(h1, openresponses.UserText("Remember: beta is 22. Reply ok.")))
	h3 := turn("main", append(h2, openresponses.UserText("Remember: gamma is 33. Reply ok.")))
	turn("fork", append(slices.Clone(h2), openresponses.UserText("What are alpha, beta and gamma, as far as you were told? And how many crates does entry 3 hold?")))
	turn("main", append(slices.Clone(h1), openresponses.UserText("What are alpha, beta and gamma, as far as you were told?")))
	turn("main", append(h3, openresponses.UserText("What are alpha, beta and gamma?")))
}

// TestLiveThinking shows whether a written session file may hold the
// same model's reasoning as thinking blocks of a signature and no text:
// a turn that reasons, then the same history with a message put before
// it, which no session continues and none can be cut for.
func TestLiveThinking(t *testing.T) {
	dir := os.Getenv("CLAUDECODE_LIVE")
	if dir == "" {
		t.Skip("CLAUDECODE_LIVE is not set")
	}
	model := os.Getenv("CLAUDECODE_LIVE_MODEL")
	if model == "" {
		model = "sonnet"
	}
	m, err := New(Options{Command: []string{"claude"}, Dir: dir, Logf: func(f string, a ...any) { t.Logf(f, a...) }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	turn := func(input openresponses.Items) openresponses.Items {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		req := openresponses.Request{Model: model, Instructions: "You are a terse test assistant.", Input: input, Reasoning: openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortHigh}}
		resp, err := openresponses.CollectStream(ctx, m, req)
		if err != nil {
			t.Fatalf("CreateStream: %v", err)
		}
		u, _ := json.Marshal(resp.Usage)
		t.Logf("%v | usage %s | %q", types(resp.Output), u, text(resp))
		return append(slices.Clone(input), resp.Output...)
	}
	h := turn(openresponses.Items{openresponses.UserText("Think it through: a farmer has 17 sheep, sells 5, then each remaining ewe (two thirds of them) has twins. How many sheep? Answer with the number.")})
	if !slices.Contains(types(h), "reasoning") {
		t.Skip("the model did not reason")
	}
	edited := append(openresponses.Items{openresponses.UserText("We are checking arithmetic today.")}, h...)
	turn(append(edited, openresponses.UserText("What number did you answer with? Reply with it alone.")))
}
