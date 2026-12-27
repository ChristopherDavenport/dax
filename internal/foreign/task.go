package foreign

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
)

// shortRunes is how much of a task's ID names it in a list: its end, which is
// what differs in the IDs of any one owner.
// mostRunes is the most it takes to tell two apart: IDs that end the same so far
// are not one owner's.
const (
	shortRunes = 8
	mostRunes  = 64
)

// Short is the end of id by which a list names a task, for ID to write: a fixed
// function of the ID, so it means the same after a resume, and longer only while
// another of ids ends the same.
func Short(id string, ids []string) string {
	for n := shortRunes; ; n++ {
		end := lastRunes(id, n)
		clash := false
		for _, other := range ids {
			clash = clash || other != id && strings.HasSuffix(other, end)
		}
		if !clash || end == id || n == mostRunes {
			return end
		}
	}
}

func lastRunes(s string, n int) string {
	at := len(s)
	for ; n > 0 && at > 0; n-- {
		_, size := utf8.DecodeLastRuneInString(s[:at])
		at -= size
	}
	return s[at:]
}

// workRunes is the most of what a task is about that a line shows.
const workRunes = 80

// Work is what the task t is about, quoted on one line: what it says itself
// (agenttool.AboutOf), and for one that does not say, the tool of the call that
// handed it back and the call's arguments. It asks no task its state.
func Work(t agenttool.Task, tool string, args json.RawMessage) string {
	if about := agenttool.AboutOf(t); about != "" {
		return strconv.Quote(cutRunes(about))
	}
	var b bytes.Buffer
	if json.Compact(&b, args) != nil {
		b.Reset()
		b.Write(args)
	}
	if b.Len() == 0 || b.String() == "{}" {
		return ID(tool)
	}
	return ID(tool) + " " + strconv.Quote(cutRunes(strings.Join(strings.Fields(b.String()), " ")))
}

func cutRunes(s string) string {
	if r := []rune(s); len(r) > workRunes {
		return string(r[:workRunes-1]) + "…"
	}
	return s
}
