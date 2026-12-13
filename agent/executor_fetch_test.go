package agent

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// A box host request is one line on the box host's standard input, with its
// method and params, and one answer line: requestOver returns the answer's
// result, and an answer that is an error names the request by its method.
func TestARequestGetsTheBoxHostsAnswerOrItsError(t *testing.T) {
	const params = `{"box":"dax-app-1f2e","token":"s3cret","id":"0123456789abcdef"}`
	for _, tc := range []struct {
		name   string
		method string
		answer string // what the box host writes back
		closed bool   // the box host closes its output with no answer
		want   string // the result, when there is one
		err    string // a part of the error, when there is one
	}{
		{name: "a drop's empty result is returned", method: box.MethodFetchDrop, answer: `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n", want: "{}"},
		{name: "an error answer names the run request", method: box.MethodFetchRun, answer: `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"no prepared fetch"}}` + "\n", err: "dax/box.fetch.run request failed: no prepared fetch"},
		{name: "an answer with no result names the prepare request", method: box.MethodFetchPrepare, answer: `{"jsonrpc":"2.0","id":1}` + "\n", err: "answer to the dax/box.fetch.prepare request has no result"},
		{name: "a stream closed with no answer names the drop request", method: box.MethodFetchDrop, closed: true, err: "closed without answering the dax/box.fetch.drop request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqR, reqW := io.Pipe()
			ansR, ansW := io.Pipe()
			// The box host checks the request, then answers; what it found is
			// sent before the answer, so it is read once requestOver returns.
			seen := make(chan string, 1)
			go func() {
				line, err := bufio.NewReader(reqR).ReadString('\n')
				if err != nil {
					seen <- "reading the request: " + err.Error()
				} else {
					var req struct {
						JSONRPC string          `json:"jsonrpc"`
						ID      int             `json:"id"`
						Method  string          `json:"method"`
						Params  json.RawMessage `json:"params"`
					}
					switch {
					case json.Unmarshal([]byte(line), &req) != nil:
						seen <- "the request is not JSON: " + line
					case req.JSONRPC != "2.0" || req.ID != 1 || req.Method != tc.method:
						seen <- "the request is " + line
					case string(req.Params) != params:
						seen <- "the request's params are " + string(req.Params)
					default:
						seen <- ""
					}
				}
				if tc.closed {
					ansW.Close()
					return
				}
				_, _ = io.WriteString(ansW, tc.answer)
				ansW.Close()
			}()
			res, err := requestOver(reqW, ansR, tc.method, json.RawMessage(params))
			ansR.Close()
			if got := <-seen; got != "" {
				t.Fatal(got)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("requestOver's error = %v, want one with %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(res) != tc.want {
				t.Errorf("requestOver = %s, want %s", res, tc.want)
			}
		})
	}
}

// A fetch needs the executor's attachment, which only a process box made for
// this dax run has, and the box host's command, which a URL executor lacks:
// each is refused alone, naming what is missing, and both let it through.
func TestAFetchNeedsAProcessBoxAndItsHost(t *testing.T) {
	attach := json.RawMessage(`{"box":"dax-app-1f2e","token":"s3cret"}`)
	argv := []string{"dax", "box", "serve"}
	for _, tc := range []struct {
		name   string
		attach json.RawMessage
		argv   []string
		err    string // a part of the refusal, when there is one
	}{
		{name: "a process box with its host's command", attach: attach, argv: argv},
		{name: "no attachment is no process box", argv: argv, err: "a process box"},
		{name: "no command is a URL executor", attach: attach, err: "the box host's command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fetchReady(tc.attach, tc.argv)
			if tc.err == "" {
				if err != nil {
					t.Fatalf("fetchReady = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("fetchReady = %v, want a refusal with %q", err, tc.err)
			}
		})
	}
}
