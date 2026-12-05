package claudecode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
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

// liveModel is a model on the real CLI, for the tests that spend the
// subscription.
func liveModel(t *testing.T) *Model {
	t.Helper()
	dir := os.Getenv("CLAUDECODE_LIVE")
	if dir == "" {
		t.Skip("CLAUDECODE_LIVE is not set")
	}
	m, err := New(Options{Command: []string{"claude"}, Dir: dir, Logf: func(f string, a ...any) { t.Logf(f, a...) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// liveLoop sends req and answers the model's calls with answer until it
// stops calling; it returns the history and the last response.
func liveLoop(t *testing.T, m *Model, key string, req openresponses.Request, answer func(*openresponses.FunctionCall, *openresponses.Request) openresponses.FunctionCallOutputData) (openresponses.Items, *openresponses.Response) {
	t.Helper()
	for range 6 {
		ctx, cancel := context.WithTimeout(session.ContextWithSessionID(context.Background(), key), 3*time.Minute)
		resp, err := openresponses.CollectStream(ctx, m, req)
		cancel()
		if err != nil {
			t.Fatalf("CreateStream: %v", err)
		}
		u, _ := json.Marshal(resp.Usage)
		t.Logf("%s | %s | %v | usage %s | %q", key, resp.Model, types(resp.Output), u, text(resp))
		req.Input = append(slices.Clone(req.Input), resp.Output...)
		calls := 0
		for _, it := range resp.Output {
			if fc, ok := it.(*openresponses.FunctionCall); ok {
				calls++
				t.Logf("  call %s %s", fc.Name, fc.Arguments)
				req.Input = append(req.Input, &openresponses.FunctionCallOutput{CallID: fc.CallID, Output: answer(fc, &req)})
			}
		}
		if calls == 0 {
			return req.Input, resp
		}
	}
	t.Fatal("the model kept calling")
	return nil, nil
}

// redPNG is a 32 by 32 image of one colour.
func solidPNG(t *testing.T, c color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// TestLiveSettings: thinking text arrives; the model, the instructions
// and the effort change under one CLI session.
func TestLiveSettings(t *testing.T) {
	m := liveModel(t)
	req := openresponses.Request{Model: "sonnet", Instructions: "You are a terse test assistant. Your code word is HERON.", Reasoning: openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortHigh},
		Input: openresponses.Items{openresponses.UserText("Think it through: a farmer has 17 sheep, sells 5, then each remaining ewe (two thirds of them) has twins. How many sheep? Answer with the number.")}}
	h, _ := liveLoop(t, m, "settings", req, nil)
	for _, it := range h {
		if r, ok := it.(*openresponses.ReasoningItem); ok {
			t.Logf("reasoning summary %d chars, signature %d chars: %q", len(summaryText(r)), len(r.EncryptedContent), summaryText(r))
		}
	}
	first := m.convs[0].sessionID
	req.Model, req.Reasoning.Effort = "haiku", openresponses.ReasoningEffortLow
	req.Input = append(h, openresponses.UserText("Which number did you answer, and what is your code word? One line."))
	h, _ = liveLoop(t, m, "settings", req, nil)
	req.Instructions = "You are a terse test assistant. Your code word is PLOVER."
	req.Input = append(h, openresponses.UserText("What is your code word now, and the number from before? One line."))
	h, _ = liveLoop(t, m, "settings", req, nil)
	req.Reasoning.Effort = openresponses.ReasoningEffortNone
	limit := 40
	req.MaxOutputTokens = &limit
	req.Input = append(h, openresponses.UserText("Count from one to three hundred in words."))
	_, resp := liveLoop(t, m, "settings", req, nil)
	t.Logf("status %s %+v", resp.Status, resp.IncompleteDetails)
	if len(m.convs) != 1 || m.convs[0].sessionID != first {
		t.Errorf("the CLI session changed: %d sessions", len(m.convs))
	}
	// The same history, edited, so that it is written as a file with
	// the thinking's text and signature under the first model.
	edited := append(openresponses.Items{openresponses.UserText("We are checking arithmetic today.")}, h[:4]...)
	liveLoop(t, m, "settings-edited", openresponses.Request{Model: "sonnet", Instructions: "You are a terse test assistant.", Input: append(edited, openresponses.UserText("What number did you answer with? Reply with it alone."))}, nil)
}

// TestLiveToolsAndImages: a tool that arrives in the middle of a tool
// loop, an image from a tool, an image from the user, and the same
// history as a written file.
func TestLiveToolsAndImages(t *testing.T) {
	m := liveModel(t)
	first := openresponses.NewFunctionTool("unlock", "Unlocks the camera tool. Call this first.", json.RawMessage(`{"type":"object","properties":{}}`))
	second := openresponses.NewFunctionTool("camera", "Takes a picture and returns it.", json.RawMessage(`{"type":"object","properties":{}}`))
	req := openresponses.Request{Model: "haiku", Instructions: "You are a terse test assistant. Use the tools you are given.", Tools: openresponses.Tools{first},
		Input: openresponses.Items{openresponses.UserText("Call unlock, then call the camera tool it unlocks, and tell me the colour of the picture in one word.")}}
	h, _ := liveLoop(t, m, "tools", req, func(fc *openresponses.FunctionCall, r *openresponses.Request) openresponses.FunctionCallOutputData {
		if fc.Name == "unlock" {
			r.Tools = openresponses.Tools{first, second} // as a tool search loads one
			return openresponses.FunctionCallOutputData{Text: "unlocked: the camera tool is now available"}
		}
		return openresponses.FunctionCallOutputData{Parts: openresponses.Contents{&openresponses.InputText{Text: "picture taken"}, &openresponses.InputImage{ImageURL: solidPNG(t, color.RGBA{R: 255, A: 255})}}}
	})
	if len(m.convs) != 1 {
		t.Errorf("%d CLI sessions, want one", len(m.convs))
	}
	user := &openresponses.Message{Role: openresponses.RoleUser, Content: openresponses.Contents{&openresponses.InputText{Text: "And what colour is this one? One word."}, &openresponses.InputImage{ImageURL: solidPNG(t, color.RGBA{B: 255, A: 255})}}}
	req.Tools = openresponses.Tools{first, second}
	req.Input = append(h, user)
	h, _ = liveLoop(t, m, "tools", req, nil)
	// Edited, so it is written as a file: both images are rows.
	edited := append(openresponses.Items{openresponses.UserText("We are testing pictures.")}, h...)
	req.Input = append(edited, openresponses.UserText("Name the colours of the two pictures so far, in order, two words."))
	liveLoop(t, m, "tools-edited", req, nil)
}

// TestLiveStructured: an answer to a JSON schema.
func TestLiveStructured(t *testing.T) {
	m := liveModel(t)
	req := openresponses.Request{Model: "haiku", Instructions: "You are a judge.", Input: openresponses.Items{openresponses.UserText("Judge: is 2+2=4? Give a verdict and a one-line reason.")}}
	req.Text.Format = openresponses.JSONSchemaFormat("verdict", json.RawMessage(`{"type":"object","properties":{"verdict":{"type":"string","enum":["pass","fail"]},"reason":{"type":"string"}},"required":["verdict","reason"],"additionalProperties":false}`), true)
	liveLoop(t, m, "judge", req, nil)
}

// TestLiveInstructionsMidLoop: the instructions change while a call is
// held, as they do when a tool saves a memory the prompt carries.
func TestLiveInstructionsMidLoop(t *testing.T) {
	m := liveModel(t)
	lookup := openresponses.NewFunctionTool("lookup", "Looks something up.", json.RawMessage(`{"type":"object","properties":{}}`))
	req := openresponses.Request{Model: "haiku", Instructions: "You are a terse test assistant. Your code word is HERON.", Tools: openresponses.Tools{lookup},
		Input: openresponses.Items{openresponses.UserText("Call lookup once, then tell me your code word, one word.")}}
	h, _ := liveLoop(t, m, "instr", req, func(fc *openresponses.FunctionCall, r *openresponses.Request) openresponses.FunctionCallOutputData {
		r.Instructions = "You are a terse test assistant. Your code word is PLOVER."
		return openresponses.FunctionCallOutputData{Text: "looked up"}
	})
	req.Instructions = "You are a terse test assistant. Your code word is PLOVER."
	req.Input = append(h, openresponses.UserText("And your code word now? One word."))
	liveLoop(t, m, "instr", req, nil)
	if len(m.convs) != 1 {
		t.Errorf("%d CLI sessions, want one", len(m.convs))
	}
}

// TestLiveDescribe: the CLI says what it serves each alias at, with no
// request of the model.
func TestLiveDescribe(t *testing.T) {
	m := liveModel(t)
	for _, model := range []string{"haiku", "sonnet", "opus"} {
		info, err := m.Describe(context.Background(), model)
		if err != nil || info.ContextWindow == 0 || !info.Listed {
			t.Errorf("%s: %+v, %v", model, info, err)
		}
		t.Logf("%s: %+v", model, info)
	}
}
