// Package foreign writes what a remote agent or server chooses, a task's ID,
// its status or what it says it is about, into a text the model reads outside
// any markers.
package foreign

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
)

// IDBytes is the most of an ID that is shown. No real ID is as long, so
// none is cut; one that is still names its task, as a prefix of it
// (ext/tasks' find).
const IDBytes = 256

var safe = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// ID is an ID, or a tool's name, cut to IDBytes: as it is when it is of
// letters, digits and . _ : - alone, which every ID dax makes is, and
// quoted otherwise.
func ID(id string) string {
	id = Cut(id, IDBytes)
	if safe.MatchString(id) {
		return id
	}
	return strconv.Quote(id)
}

// statusBytes is the most of a status that is quoted, its quotes and
// escapes counted.
const statusBytes = 34

// Status is a task's status: one agenttool knows as it is, and any other,
// which is a server's own string, on one line and quoted.
func Status(s agenttool.TaskStatus) string {
	switch s {
	case agenttool.TaskWorking, agenttool.TaskInputRequired, agenttool.TaskCompleted, agenttool.TaskFailed, agenttool.TaskCancelled:
		return string(s)
	}
	return Quote(strings.Join(strings.Fields(string(s)), " "), statusBytes)
}

// Quote is s quoted, cut at a character until it takes at most n bytes, n
// being at least 2.
func Quote(s string, n int) string {
	q := strconv.Quote(s)
	for c := min(len(s), n); len(q) > n && c > 0; {
		c--
		q = strconv.Quote(Cut(s, c))
	}
	return q
}

// Cut is s cut to at most n bytes at a character.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
