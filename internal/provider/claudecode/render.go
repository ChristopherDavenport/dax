package claudecode

import (
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/openresponses"
)

// The kinds of request item the CLI's session accounts for. Reasoning
// and extension items are not among them: the CLI keeps its own
// thinking, and the loop may or may not send them back.
const (
	kindInput     = iota // a message that is not the assistant's
	kindAssistant        // the assistant's message
	kindCall             // a function call
	kindOutput           // a function call's output
	kindOther            // a compaction or a reference: never something the CLI saw
)

// sigItem is a request item with its fingerprint: enough of it to tell
// whether two requests share a history, and no more, so that a loop
// that normalises what it replays still matches.
type sigItem struct {
	idx    int // its index in the input
	kind   int
	fp     string
	callID string
	item   openresponses.Item
}

// significant is the items of in that a session accounts for.
func significant(in openresponses.Items) []sigItem {
	var out []sigItem
	for i, it := range in {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleAssistant {
				out = append(out, sigItem{idx: i, kind: kindAssistant, fp: "assistant", item: it})
			} else {
				out = append(out, sigItem{idx: i, kind: kindInput, fp: string(v.Role) + ":" + hash(v.Text()), item: it})
			}
		case *openresponses.FunctionCall:
			out = append(out, sigItem{idx: i, kind: kindCall, fp: "call:" + v.CallID + ":" + v.Name, callID: v.CallID, item: it})
		case *openresponses.FunctionCallOutput:
			out = append(out, sigItem{idx: i, kind: kindOutput, fp: "output:" + v.CallID, callID: v.CallID, item: it})
		case *openresponses.Compaction, *openresponses.ItemReference:
			out = append(out, sigItem{idx: i, kind: kindOther, fp: it.ItemType() + ":" + hash(fmt.Sprint(it)), item: it})
		}
	}
	return out
}

func fingerprints(items []sigItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.fp
	}
	return out
}

// prefix reports whether seen is the start of items.
func prefix(seen []string, items []sigItem) bool {
	if len(seen) > len(items) {
		return false
	}
	for i, fp := range seen {
		if items[i].fp != fp {
			return false
		}
	}
	return true
}

func allInput(items []sigItem) bool {
	for _, it := range items {
		if it.kind != kindInput {
			return false
		}
	}
	return true
}

// maxRendered is how much of one item's text the rendered history
// keeps.
const maxRendered = 16 << 10

// render is earlier history as plain text, for a CLI session that
// never saw it. It is lossy: no images, no thinking, long results cut.
func render(items []sigItem) string {
	var b strings.Builder
	b.WriteString("<earlier-conversation>\nThis conversation began before the current session. What follows is a transcript of it so far, for context; continue from it.\n")
	for _, it := range items {
		switch v := it.item.(type) {
		case *openresponses.Message:
			fmt.Fprintf(&b, "\n[%s]\n%s\n", v.Role, clip(v.Text()))
		case *openresponses.FunctionCall:
			fmt.Fprintf(&b, "\n[assistant called tool %s, call %s]\n%s\n", v.Name, v.CallID, clip(v.Arguments))
		case *openresponses.FunctionCallOutput:
			fmt.Fprintf(&b, "\n[result of call %s]\n%s\n", v.CallID, clip(v.Output.String()))
		default:
			fmt.Fprintf(&b, "\n[%s: earlier conversation not shown]\n", it.item.ItemType())
		}
	}
	b.WriteString("</earlier-conversation>\n")
	return b.String()
}

func clip(s string) string {
	if len(s) <= maxRendered {
		return s
	}
	return s[:maxRendered] + fmt.Sprintf("\n[... %d more bytes not shown]", len(s)-maxRendered)
}

func textBlock(s string) map[string]any {
	return map[string]any{"type": "text", "text": s}
}

// messageBlocks is a message's content as the Messages API's content
// blocks. A message that is not the user's is marked, since the CLI
// takes user messages alone.
func messageBlocks(m *openresponses.Message) []map[string]any {
	var out []map[string]any
	for _, p := range m.Content {
		switch v := p.(type) {
		case *openresponses.InputText:
			text := v.Text
			if m.Role != openresponses.RoleUser {
				text = "<" + string(m.Role) + "-message>\n" + text + "\n</" + string(m.Role) + "-message>"
			}
			out = append(out, textBlock(text))
		case *openresponses.InputImage:
			if mime, data, ok := dataURL(v.ImageURL); ok {
				out = append(out, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mime, "data": data}})
			} else {
				out = append(out, textBlock("[image omitted: not inline data]"))
			}
		default:
			out = append(out, textBlock("["+p.ContentType()+" omitted]"))
		}
	}
	return out
}

func allText(blocks []map[string]any) bool {
	for _, b := range blocks {
		if b["type"] != "text" {
			return false
		}
	}
	return true
}

func joinText(blocks []map[string]any) string {
	var b strings.Builder
	for _, blk := range blocks {
		s, _ := blk["text"].(string)
		b.WriteString(s)
	}
	return b.String()
}
