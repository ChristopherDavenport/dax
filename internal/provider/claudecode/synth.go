package claudecode

import (
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ChristopherDavenport/openresponses"
)

// A request that no CLI session continues still has a history the model
// must see: the loop compacted it, forked it, moved its head back or
// edited it, the model or the instructions changed, or the session
// began under another provider. The CLI resumes a session from the file
// it keeps for it, and takes a file it did not write: rows of user and
// assistant messages chained by parentUuid. So the history is written
// as such a file, in the directory the CLI keeps this working
// directory's sessions in, and the CLI is started with --resume on its
// ID. The session then continues in that file like any other, and a
// later process resumes it by the same ID.

// synthOptions is what a written session file says of itself.
type synthOptions struct {
	sessionID string
	cwd       string
	version   string // the CLI's, which it writes on every row
	model     string // the model the request asks for
	// resolved is the name the CLI resolves model to, which its own
	// rows carry; empty when no session has said. The CLI sends a
	// row's thinking back only when the row names the model it runs.
	resolved string
	// thinking writes the reasoning items the same model produced, as
	// thinking blocks holding their signature; see thinkable.
	thinking bool
	now      time.Time
}

// toolUseID is the form the Messages API takes for a tool_use ID. A
// call made under another provider may have one outside it.
var toolUseID = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// synthRow is one message being assembled.
type synthRow struct {
	role   string
	blocks []map[string]any
}

// synthesize is items as the rows of a CLI session file, and how many
// rows it wrote. Messages become text and image blocks, a function call
// a tool_use under the bridge's prefix, its output a tool_result. What
// the Messages API would refuse is repaired: a call with no output is
// given one that says so, an output with no call becomes text, and a
// history that opens on the assistant is given a user message to open
// on. Items of other kinds (extension items, another provider's
// reasoning) are left out.
func synthesize(items openresponses.Items, o synthOptions) ([]byte, int) {
	var rows []synthRow
	var open []string // tool_use IDs of the last assistant row, unanswered
	add := func(role string, blocks ...map[string]any) {
		if n := len(rows); n > 0 && rows[n-1].role == role {
			rows[n-1].blocks = append(rows[n-1].blocks, blocks...)
			return
		}
		rows = append(rows, synthRow{role: role, blocks: blocks})
	}
	// settle answers the calls nothing answered before the conversation
	// moved on.
	settle := func() {
		for _, id := range open {
			add("user", map[string]any{"type": "tool_result", "tool_use_id": id, "content": "[No result was recorded for this call.]"})
		}
		open = nil
	}
	eligible := thinkable(items, o.model)
	for i, it := range items {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleAssistant {
				settle()
				if text := v.Text(); text != "" {
					add("assistant", textBlock(text))
				}
				continue
			}
			settle()
			add("user", messageBlocks(v)...)
		case *openresponses.ReasoningItem:
			if o.thinking && eligible[i] {
				settle()
				add("assistant", map[string]any{"type": "thinking", "thinking": summaryText(v), "signature": v.EncryptedContent})
			}
		case *openresponses.FunctionCall:
			if len(rows) == 0 || rows[len(rows)-1].role != "assistant" {
				settle()
			}
			id := toolUseID.ReplaceAllString(v.CallID, "_")
			var input any
			if json.Unmarshal([]byte(v.Arguments), &input) != nil {
				input = map[string]any{"arguments": v.Arguments}
			}
			if _, ok := input.(map[string]any); !ok {
				input = map[string]any{"arguments": input}
			}
			add("assistant", map[string]any{"type": "tool_use", "id": id, "name": toolPrefix + v.Name, "input": input})
			open = append(open, id)
		case *openresponses.FunctionCallOutput:
			id := toolUseID.ReplaceAllString(v.CallID, "_")
			at := -1
			for j, have := range open {
				if have == id {
					at = j
				}
			}
			if at < 0 {
				// Its call is not in this history: a fold kept the
				// result and summarised the call.
				settle()
				add("user", textBlock("[Result of an earlier tool call]\n"+v.Output.String()))
				continue
			}
			open = append(open[:at], open[at+1:]...)
			add("user", map[string]any{"type": "tool_result", "tool_use_id": id, "content": resultBlocks(v.Output)})
		}
	}
	settle()
	if len(rows) > 0 && rows[0].role == "assistant" {
		rows = append([]synthRow{{role: "user", blocks: []map[string]any{textBlock("[The conversation continues from an earlier point.]")}}}, rows...)
	}

	var out strings.Builder
	parent := any(nil)
	stamp := o.now.UTC().Format("2006-01-02T15:04:05.000Z")
	for _, r := range rows {
		id := newUUID()
		var message map[string]any
		if r.role == "assistant" {
			stop := "end_turn"
			for _, b := range r.blocks {
				if b["type"] == "tool_use" {
					stop = "tool_use"
				}
			}
			message = map[string]any{
				"id": "msg_dax" + strings.ReplaceAll(id, "-", "")[:20], "type": "message", "role": "assistant", "model": cmp.Or(o.resolved, o.model),
				"content": r.blocks, "stop_reason": stop, "stop_sequence": nil,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			}
		} else {
			message = map[string]any{"role": "user", "content": r.blocks}
			if len(r.blocks) == 1 && r.blocks[0]["type"] == "text" {
				message["content"] = r.blocks[0]["text"]
			}
		}
		row, err := json.Marshal(map[string]any{
			"type": r.role, "uuid": id, "parentUuid": parent, "sessionId": o.sessionID, "isSidechain": false,
			"cwd": o.cwd, "timestamp": stamp, "userType": "external", "version": o.version, "message": message,
		})
		if err != nil {
			return nil, 0
		}
		out.Write(row)
		out.WriteByte('\n')
		parent = id
	}
	return []byte(out.String()), len(rows)
}

// resultBlocks is a function call's output as a tool_result's content.
func resultBlocks(out openresponses.FunctionCallOutputData) any {
	if out.Parts == nil {
		return out.Text
	}
	var blocks []map[string]any
	for _, p := range out.Parts {
		switch v := p.(type) {
		case *openresponses.InputText:
			blocks = append(blocks, textBlock(v.Text))
		case *openresponses.InputImage:
			if mime, data, ok := dataURL(v.ImageURL); ok {
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mime, "data": data}})
			} else {
				blocks = append(blocks, textBlock("[image omitted: not inline data]"))
			}
		default:
			blocks = append(blocks, textBlock("["+p.ContentType()+" omitted]"))
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return blocks
}

// thinkable marks the reasoning items of items that may be written back
// as thinking blocks for a request to model: those Claude issued, with
// a signature, under a CLI session that was asked for the same model.
// The session is the one the nearest claudecode.session item before the
// reasoning names. A signature is only good for the model that made it,
// so reasoning from another model, another provider's adapter or an
// unknown source is never written.
func thinkable(items openresponses.Items, model string) map[int]bool {
	out := map[int]bool{}
	same := false
	for i, it := range items {
		switch v := it.(type) {
		case *openresponses.UnknownItem:
			if v.Type != Slug+"session" {
				continue
			}
			var p struct {
				Requested string `json:"requested_model"`
				Model     string `json:"model"`
			}
			same = json.Unmarshal(v.Raw, &p) == nil && model != "" && (p.Requested == model || p.Model == model)
		case *openresponses.ReasoningItem:
			issuer, _ := v.Extra[openresponses.MemberIssuer].(string)
			if same && issuer == "anthropic" && v.EncryptedContent != "" {
				out[i] = true
			}
		}
	}
	return out
}

// slug is a working directory as the CLI names its sessions' directory
// under ~/.claude/projects: every character but a letter or a digit
// becomes a hyphen.
func slug(dir string) string {
	return regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(dir, "-")
}

// resolvedIn is the name the CLI resolved model to, as the last
// claudecode.session item of items that was asked for model says.
func resolvedIn(items openresponses.Items, model string) string {
	out := ""
	for _, it := range items {
		u, ok := it.(*openresponses.UnknownItem)
		if !ok || u.Type != Slug+"session" {
			continue
		}
		var p struct {
			Requested string `json:"requested_model"`
			Model     string `json:"model"`
		}
		if json.Unmarshal(u.Raw, &p) == nil && p.Requested == model && p.Model != "" {
			out = p.Model
		}
	}
	return out
}

// summaryText is a reasoning item's summary, which is the thinking text
// the provider returned with the signature.
func summaryText(r *openresponses.ReasoningItem) string {
	var b strings.Builder
	for _, c := range r.Summary {
		if s, ok := c.(*openresponses.SummaryText); ok {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}
