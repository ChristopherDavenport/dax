package a2a_test

// What a scripted model reads, and how it waits for a peer's answer: a
// message's call returns at once with a task, so a model that wants the answer
// ends its turn (waiting), and reads it as the call's late result, which the
// scripts take as what the call returned (sentInput).

import (
	"context"
	"regexp"
	"strings"

	"github.com/ChristopherDavenport/openresponses"
)

// lateSend is a peer_send's late result as its frame words it: the call, and
// what it holds.
var lateSend = regexp.MustCompile(`(?s)^\[The late result of your call "([^"]+)" \("peer_send"\).*?<<<delivered-data\n(.*)\ndelivered-data>>>`)

// presented is the input a model is sent.
func presented(req openresponses.Request) openresponses.Items {
	out, _, err := openresponses.Present(req, "test")
	if err != nil {
		// A fake model has no t: a panic in its stream fails the test
		// loudly, which a fallback to the true input would not.
		panic("presented: openresponses.Present: " + err.Error())
	}
	return out.Input
}

// sentInput is presented, with each message's late result in the place of
// what its call returned.
func sentInput(req openresponses.Request) openresponses.Items {
	in := presented(req)
	answers := map[string]string{}
	for _, it := range in {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			if late := lateSend.FindStringSubmatch(m.Text()); late != nil {
				answers[late[1]] = late[2]
			}
		}
	}
	var out openresponses.Items
	for _, it := range in {
		switch v := it.(type) {
		case *openresponses.Message:
			if late := lateSend.FindStringSubmatch(v.Text()); late != nil && v.Role == openresponses.RoleUser {
				continue
			}
		case *openresponses.FunctionCallOutput:
			if answer, ok := answers[v.CallID]; ok {
				o := *v
				o.Output.Text = answer
				it = &o
			}
		}
		out = append(out, it)
	}
	return out
}

// waiting is a scripted model that ends its turn where the last thing it was
// told is that a message of its own is being worked on: the answer wakes it.
// It says nothing, which a peer's caller is told nothing of.
type waiting struct {
	openresponses.Streamer
	// but is a peer whose answer it does not wait for.
	but string
}

func (w waiting) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := presented(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.HasPrefix(o.Output.Text, "The message to the peer ") &&
		!(w.but != "" && strings.HasPrefix(o.Output.Text, "The message to the peer "+w.but+",")) {
		return openresponses.NewEmitter(sink, openresponses.NewResponse(req)).Complete()
	}
	return w.Streamer.CreateStream(ctx, req, sink)
}
