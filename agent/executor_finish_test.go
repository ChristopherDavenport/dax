package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// A process box's finish is one request on the box host's standard
// input and one answer on its standard output: finishOver returns the
// answer's result, or the error the answer or the stream says, and the
// request names the box's attachment.
func TestAFinishGetsTheBoxHostsAnswerOrItsError(t *testing.T) {
	attach := json.RawMessage(`{"box":"dax-app-1f2e","token":"s3cret"}`)
	wantAttach := box.Attachment{Box: "dax-app-1f2e", Token: "s3cret"}
	const result = `{"box":"dax-app-1f2e","finished":"2026-12-12T10:00:00Z","removed":true,"branches":["dax/work"]}`
	for _, tc := range []struct {
		name   string
		answer string // what the box host writes back
		closed bool   // the box host closes its output with no answer
		want   string // the result, when there is one
		err    string // a part of the error, when there is one
	}{
		{"a result is returned as it was answered", `{"jsonrpc":"2.0","id":1,"result":` + result + `}` + "\n", false, result, ""},
		{"an error answer is an error with its message", `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"box dax-app-1f2e is not a process box"}}` + "\n", false, "", "is not a process box"},
		{"an answer with no result is an error", `{"jsonrpc":"2.0","id":1}` + "\n", false, "", "has no result"},
		{"a stream closed with no answer is an error", "", true, "", "closed without answering"},
		{"a line over maxBoxLine is an error", strings.Repeat("x", maxBoxLine+1) + "\n", false, "", "is over"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqR, reqW := io.Pipe()
			ansR, ansW := io.Pipe()
			// The box host checks the request, then answers; what it found is
			// sent before the answer, so it is read once finishOver returns.
			seen := make(chan string, 1)
			go func() {
				line, err := bufio.NewReader(reqR).ReadString('\n')
				if err != nil {
					seen <- "reading the request: " + err.Error()
				} else {
					var req struct {
						JSONRPC string         `json:"jsonrpc"`
						ID      int            `json:"id"`
						Method  string         `json:"method"`
						Params  box.Attachment `json:"params"`
					}
					switch {
					case json.Unmarshal([]byte(line), &req) != nil:
						seen <- "the request is not JSON: " + line
					case req.JSONRPC != "2.0" || req.ID != 1 || req.Method != box.MethodFinish:
						seen <- "the request is " + line
					case req.Params != wantAttach:
						seen <- "the request names " + line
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
			res, err := finishOver(reqW, ansR, attach)
			ansR.Close()
			if got := <-seen; got != "" {
				t.Fatal(got)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("finishOver's error = %v, want one with %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(res) != tc.want {
				t.Errorf("finishOver = %s, want %s", res, tc.want)
			}
		})
	}
}

// A session that is not in a process box finishes nothing: FinishBox
// returns nil and no error, and starts nothing.
func TestAnExecutorOutsideAProcessBoxHasNothingToFinish(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t.Setenv(executorRoot, t.TempDir())
	ex, err := DialExecutor(ctx, []string{os.Args[0]}, ExecutorOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	res, err := ex.FinishBox(ctx)
	if res != nil || err != nil {
		t.Errorf("FinishBox = %s, %v; want nil and no error", res, err)
	}
}
