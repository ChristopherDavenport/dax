package dax

import "testing"

// TestBoxDiscardedLine is what a finish says of the paths it discarded: none
// for none, the count with the first five of the paths, and how many more
// there are beyond those five, which is counted from the total.
func TestBoxDiscardedLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		total int
		want  string
	}{
		{name: "none", want: ""},
		{name: "one path", paths: []string{"a/b.txt"}, total: 1,
			want: "1 path outside any repository was discarded: a/b.txt"},
		{name: "five paths", paths: []string{"a", "b", "c", "d", "e"}, total: 5,
			want: "5 paths outside any repository were discarded: a, b, c, d, e"},
		{name: "seven paths, five said", paths: []string{"a", "b", "c", "d", "e", "f", "g"}, total: 7,
			want: "7 paths outside any repository were discarded: a, b, c, d, e, and 2 more"},
		{name: "more than the paths listed", paths: []string{"a", "b", "c", "d", "e", "f"}, total: 250,
			want: "250 paths outside any repository were discarded: a, b, c, d, e, and 245 more"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := discardedLine(tc.paths, tc.total); got != tc.want {
				t.Errorf("discardedLine = %q, want %q", got, tc.want)
			}
		})
	}
}
