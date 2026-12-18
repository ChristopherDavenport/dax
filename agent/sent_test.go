package agent

import "github.com/ChristopherDavenport/openresponses"

// sentInput is a request's input as the model is sent it: what an
// adapter does with the offers the loop made, a late output as dax's frame
// of it and an event as its frame, by openresponses.Present. A fake model
// that reads the input reads what a real one would.
func sentInput(req openresponses.Request) openresponses.Items {
	out, _, err := openresponses.Present(req, "test")
	if err != nil {
		// A fake model has no t: a panic in its stream fails the test
		// loudly, which a fallback to the true input would not.
		panic("sentInput: openresponses.Present: " + err.Error())
	}
	return out.Input
}
