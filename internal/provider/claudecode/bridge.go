package claudecode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/internal/authn"
	"github.com/ChristopherDavenport/openresponses"
)

// serverName is the name the bridge has in the CLI's MCP config; the
// model sees each tool as toolPrefix + its name.
const (
	serverName = "dax"
	toolPrefix = "mcp__" + serverName + "__"
)

// toolUseIDMeta is the member of a tools/call's _meta in which Claude
// Code names the tool_use block the call answers.
const toolUseIDMeta = "claudecode/toolUseId"

// bridge is the MCP server one CLI process calls its tools on. It runs
// none of them: a call is held until the agent loop, which ran the tool
// under its own policy, supplies the result by the call's ID.
type bridge struct {
	srv   *mcp.Server
	ln    net.Listener
	hs    *http.Server
	token string

	mu    sync.Mutex
	tools map[string]string     // tool name to a hash of its definition
	held  map[string]chan *held // by tool_use ID
	// expect is the calls the model made that no tools/call has claimed
	// yet, in the model's order, for a CLI that names no tool_use ID.
	expect []expected
	// lists counts the tools/list requests answered, so that a change
	// of the tools can wait for the CLI to have read it.
	lists int
}

type expected struct{ id, name string }

// held is what releases a held call: the tool's result, or the reason
// there will be none.
type held struct {
	result *mcp.CallToolResult
}

// newBridge listens on a loopback port of the system's choosing. Only a
// request carrying its token is served.
func newBridge() (*bridge, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	b := &bridge{
		token: hex.EncodeToString(raw[:]),
		tools: map[string]string{},
		held:  map[string]chan *held{},
	}
	b.srv = mcp.NewServer(&mcp.Implementation{Name: serverName, Version: "0"}, nil)
	b.srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if method == "tools/list" {
				b.mu.Lock()
				b.lists++
				b.mu.Unlock()
			}
			return res, err
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b.ln = ln
	tokens := authn.New(map[string]struct{}{b.token: {}})
	next := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return b.srv }, nil)
	b.hs = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := tokens.Principal(r); err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = b.hs.Serve(ln) }()
	return b, nil
}

// config is the --mcp-config document that points the CLI at the
// bridge. It holds the token, so it goes in a private file, never on
// the command line.
func (b *bridge) config() ([]byte, error) {
	return json.Marshal(map[string]any{"mcpServers": map[string]any{serverName: map[string]any{
		"type":    "http",
		"url":     "http://" + b.ln.Addr().String() + "/mcp",
		"headers": map[string]string{"Authorization": "Bearer " + b.token},
	}}})
}

func (b *bridge) close() {
	_ = b.hs.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, ch := range b.held {
		close(ch)
		delete(b.held, id)
	}
}

// setTools makes the served tools those of a request and reports
// whether anything changed. The SDK tells a connected client when the
// list changes.
// awaitList waits until the CLI has listed the tools again since mark,
// which setTools returned with a change, and reports whether it did.
func (b *bridge) awaitList(mark int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		b.mu.Lock()
		n := b.lists
		b.mu.Unlock()
		if n > mark {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// names is the tools served.
func (b *bridge) names() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.tools))
}

func (b *bridge) setTools(tools openresponses.Tools) (bool, int) {
	want := map[string]*openresponses.FunctionTool{}
	for _, t := range tools {
		if f, ok := t.(*openresponses.FunctionTool); ok {
			want[f.Name] = f
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	changed, mark := false, b.lists
	for name := range b.tools {
		if _, ok := want[name]; !ok {
			b.srv.RemoveTools(name)
			delete(b.tools, name)
			changed = true
		}
	}
	for name, f := range want {
		schema := f.Parameters
		if len(schema) == 0 || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		sum := sha256.Sum256(append([]byte(f.Description+"\x00"), schema...))
		hash := hex.EncodeToString(sum[:])
		if b.tools[name] == hash {
			continue
		}
		b.srv.AddTool(&mcp.Tool{Name: name, Description: f.Description, InputSchema: schema}, b.handle)
		b.tools[name] = hash
		changed = true
	}
	return changed, mark
}

// slot is the channel a call's result arrives on, made by whichever
// comes first: the CLI's tools/call or the loop's output.
func (b *bridge) slot(id string) chan *held {
	ch, ok := b.held[id]
	if !ok {
		ch = make(chan *held, 1)
		b.held[id] = ch
	}
	return ch
}

// expectCall records a call the model made, so a tools/call that names
// no tool_use ID can still be matched to it.
func (b *bridge) expectCall(id, name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expect = append(b.expect, expected{id, name})
}

// release answers the call id with the loop's output. The CLI delivers
// parallel calls one at a time, so the output may be here before the
// call is.
func (b *bridge) release(id string, out openresponses.FunctionCallOutputData) {
	b.mu.Lock()
	ch := b.slot(id)
	b.mu.Unlock()
	select {
	case ch <- &held{result: toolResult(out)}:
	default: // answered already
	}
}

// forget drops what is known of every outstanding call: the CLI was
// interrupted and has answered them itself.
func (b *bridge) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expect = nil
	for id, ch := range b.held {
		close(ch)
		delete(b.held, id)
	}
}

func (b *bridge) handle(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, _ := req.Params.Meta[toolUseIDMeta].(string)
	b.mu.Lock()
	if id == "" {
		for _, e := range b.expect {
			if e.name == req.Params.Name {
				id = e.id
				break
			}
		}
	}
	if id == "" {
		b.mu.Unlock()
		return nil, errors.New("claudecode: a tool call the model's stream did not announce")
	}
	for i, e := range b.expect {
		if e.id == id {
			b.expect = append(b.expect[:i], b.expect[i+1:]...)
			break
		}
	}
	ch := b.slot(id)
	b.mu.Unlock()
	select {
	case h, ok := <-ch:
		b.mu.Lock()
		if b.held[id] == ch {
			delete(b.held, id)
		}
		b.mu.Unlock()
		if !ok || h == nil {
			return nil, errors.New("claudecode: the call was abandoned")
		}
		return h.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// toolResult is a function_call_output as an MCP tool result: its text,
// and its images where they are inline data.
func toolResult(out openresponses.FunctionCallOutputData) *mcp.CallToolResult {
	res := &mcp.CallToolResult{}
	if out.Parts == nil {
		res.Content = []mcp.Content{&mcp.TextContent{Text: out.Text}}
		return res
	}
	for _, p := range out.Parts {
		switch v := p.(type) {
		case *openresponses.InputText:
			res.Content = append(res.Content, &mcp.TextContent{Text: v.Text})
		case *openresponses.InputImage:
			if mime, data, ok := dataURL(v.ImageURL); ok {
				res.Content = append(res.Content, &mcp.ImageContent{Data: data, MIMEType: mime})
			} else {
				res.Content = append(res.Content, &mcp.TextContent{Text: "[image omitted: not inline data]"})
			}
		default:
			res.Content = append(res.Content, &mcp.TextContent{Text: "[" + p.ContentType() + " omitted]"})
		}
	}
	if len(res.Content) == 0 {
		res.Content = []mcp.Content{&mcp.TextContent{}}
	}
	return res
}

// dataURL splits a base64 data: URL into its media type and bytes.
func dataURL(u string) (mime string, data []byte, ok bool) {
	rest, found := strings.CutPrefix(u, "data:")
	if !found {
		return "", nil, false
	}
	head, body, found := strings.Cut(rest, ",")
	if !found || !strings.HasSuffix(head, ";base64") {
		return "", nil, false
	}
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", nil, false
	}
	return strings.TrimSuffix(head, ";base64"), data, true
}
