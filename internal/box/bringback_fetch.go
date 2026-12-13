package box

// This file is box_fetch's bring-back: the files a fetch changed in its scratch
// copy written back into the clone, all or nothing. The box wrote the clone and
// the fetch's commands ran in the scratch copy with network, so both are read
// and written only through os.Root: no link is followed, no file that is not
// regular is opened, and a file over snapFileLimit is refused. Nothing here
// runs git.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// FetchedFile is one path a fetch brought back into the clone, and how.
type FetchedFile struct {
	Path string // slash-separated, relative to the repository root
	How  string // "whole", "fields <comma-separated members>", or "new"
}

// errNotObject is what a file that is not a JSON object is refused with.
var errNotObject = errors.New("want a JSON object")

// BringBack writes what a fetch changed in its scratch copy back into the clone
// of snap, and returns each path written, sorted by path. The candidates are
// every copied manifest and every regular file the fetch's back section names
// that sits beside a copied manifest, so that a lockfile the fetch created
// comes back. A stub is never a candidate. Every candidate is checked before
// anything is written: a scratch file the fetch deleted or replaced, a change
// the back section does not name, and a clone file that changed since the
// snapshot each refuse the whole bring-back, and the clone is left as it was.
// A whole file replaces the clone's file; a JSON file takes only its named
// members from the scratch copy, and keeps the rest of the clone's file.
func BringBack(snap Snap, f Fetch, scratch string) ([]FetchedFile, error) {
	clone, err := os.OpenRoot(snap.Root)
	if err != nil {
		return nil, fmt.Errorf("the clone: %w", err)
	}
	defer clone.Close()
	s, err := os.OpenRoot(scratch)
	if err != nil {
		return nil, fmt.Errorf("the scratch directory: %w", err)
	}
	defer s.Close()
	cands, err := bringBackCandidates(snap, f, s)
	if err != nil {
		return nil, err
	}
	var plan []pendingWrite
	for _, rel := range cands {
		w, err := planBringBack(clone, s, snap, f, rel)
		if err != nil {
			return nil, err
		}
		if w != nil {
			plan = append(plan, *w)
		}
	}
	var out []FetchedFile
	for i, w := range plan {
		if err := writeIn(clone, w.path, w.data, w.mode); err != nil {
			return nil, fmt.Errorf("bringing back %s (%d of %d; the %d before it were written): %w", w.path, i+1, len(plan), i, err)
		}
		out = append(out, FetchedFile{Path: w.path, How: w.how})
	}
	slices.SortFunc(out, func(a, b FetchedFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// bringBackCandidates returns the paths that may come back, sorted: every
// copied manifest, and each regular file of the scratch copy that a Whole
// pattern or a JSONFields key names, in a directory where a copied manifest
// is. The scratch copy is listed only in those directories. A stub is dropped.
func bringBackCandidates(snap Snap, f Fetch, scratch *os.Root) ([]string, error) {
	cands := map[string]bool{}
	dirs := map[string]bool{}
	for p := range snap.Files {
		cands[p] = true
		dirs[path.Dir(p)] = true
	}
	for _, d := range sortedNames(dirs) {
		ents, err := scratchEntries(scratch, d)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			rel := path.Join(d, e.Name())
			if e.Type().IsRegular() && (matchAny(f.Back.Whole, rel) || len(jsonMembersFor(f, rel)) > 0) {
				cands[rel] = true
			}
		}
	}
	for _, p := range snap.Stubs {
		delete(cands, p)
	}
	return sortedNames(cands), nil
}

// scratchEntries lists the directory d of the scratch copy. A directory that is
// absent, or not a real directory, lists nothing: each copied manifest in it is
// then read and refused as deleted or replaced.
func scratchEntries(scratch *os.Root, d string) ([]fs.DirEntry, error) {
	fi, err := lstatIn(scratch, d)
	if err != nil || !fi.IsDir() {
		return nil, nil
	}
	dir, err := scratch.Open(d)
	if err != nil {
		return nil, fmt.Errorf("the scratch copy of %s: %w", d, err)
	}
	defer dir.Close()
	ents, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("the scratch copy of %s: %w", d, err)
	}
	return ents, nil
}

// pendingWrite is one file BringBack has checked and will write.
type pendingWrite struct {
	path string
	how  string
	data []byte
	mode fs.FileMode
}

// planBringBack checks one candidate and returns what to write for it, or nil
// when the clone already holds the scratch version. It writes nothing.
func planBringBack(clone, scratch *os.Root, snap Snap, f Fetch, rel string) (*pendingWrite, error) {
	want, inSnap := snap.Files[rel]
	sfi, err := lstatIn(scratch, rel)
	if inSnap && (err != nil || !sfi.Mode().IsRegular()) {
		return nil, fmt.Errorf("%s was deleted or replaced by the fetch: the scratch copy is not a regular file", rel)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	if !sfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: want a regular file in the scratch copy", rel)
	}
	scr, err := readRegular(scratch, rel, sfi)
	if err != nil {
		return nil, err
	}
	if inSnap && contentSum(scr) == want {
		return nil, nil
	}
	whole := matchAny(f.Back.Whole, rel)
	members := jsonMembersFor(f, rel)
	var how string
	switch {
	case !inSnap:
		how = "new"
	case whole:
		how = "whole"
	case len(members) > 0:
		how = "fields " + strings.Join(members, ",")
	default:
		return nil, fmt.Errorf("%s changed in the fetch and is not one the ecosystem brings back", rel)
	}
	data := scr
	mode := fs.FileMode(0o644)
	if !inSnap {
		if _, err := lstatIn(clone, rel); !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s changed in the box since the snapshot", rel)
		}
		return &pendingWrite{path: rel, how: how, data: data, mode: mode}, nil
	}
	cfi, cur, err := cloneCopy(clone, rel, want)
	if err != nil {
		return nil, err
	}
	mode = cfi.Mode().Perm()
	if !whole {
		data, err = mergeFields(rel, cur, scr, members)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(data, cur) {
			return nil, nil
		}
	}
	return &pendingWrite{path: rel, how: how, data: data, mode: mode}, nil
}

// cloneCopy returns the clone's file rel with its content, which must be the
// regular file of hash want that the snapshot copied.
func cloneCopy(clone *os.Root, rel, want string) (fs.FileInfo, []byte, error) {
	cfi, err := lstatIn(clone, rel)
	if err == nil && cfi.Mode().IsRegular() {
		var cur []byte
		cur, err = readRegular(clone, rel, cfi)
		if err == nil && contentSum(cur) == want {
			return cfi, cur, nil
		}
	}
	return nil, nil, fmt.Errorf("%s changed in the box since the snapshot", rel)
}

// matchAny reports whether a manifest pattern in patterns names rel.
func matchAny(patterns []string, rel string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return MatchManifest(p, rel) })
}

// jsonMembersFor returns the JSON members the back section brings back from
// rel: the members of every JSONFields key that names rel, each once, in key
// order. It is empty when no key names rel.
func jsonMembersFor(f Fetch, rel string) []string {
	var out []string
	for _, k := range sortedNames(f.Back.JSONFields) {
		if !MatchManifest(k, rel) {
			continue
		}
		for _, m := range f.Back.JSONFields[k] {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// lstatIn returns the information of rel in root without following a link.
// Every element of rel above the last must be a real directory; the last is
// returned as it is, a link included.
func lstatIn(root *os.Root, rel string) (fs.FileInfo, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		fi, err := root.Lstat(p)
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return fi, nil
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("%s: want a directory, not a link or a file, on the way to %s", p, rel)
		}
	}
	return nil, fmt.Errorf("%s: no path", rel)
}

// readRegular returns the content of rel in root. The file is opened
// non-blocking and must still be the regular file before, which lstatIn saw,
// and no larger than snapFileLimit.
func readRegular(root *os.Root, rel string, before fs.FileInfo) ([]byte, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	if !fi.Mode().IsRegular() || !os.SameFile(fi, before) {
		return nil, fmt.Errorf("%s: want the regular file that was checked, not a link, a FIFO or a file that changed", rel)
	}
	if fi.Size() > snapFileLimit {
		return nil, fmt.Errorf("%s is larger than %d bytes", rel, snapFileLimit)
	}
	b, err := io.ReadAll(io.LimitReader(f, snapFileLimit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	if int64(len(b)) > snapFileLimit {
		return nil, fmt.Errorf("%s is larger than %d bytes", rel, snapFileLimit)
	}
	return b, nil
}

// contentSum is the sha256 hex of b, as a snapshot records a copied file.
func contentSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// writeIn replaces the clone's file rel with data. The new content goes to a
// file of a temporary name beside rel, created exclusively with the mode, and
// is renamed over rel, so the entry at rel is replaced and no link it holds is
// written through. The temporary file is removed when any step fails.
func writeIn(clone *os.Root, rel string, data []byte, mode fs.FileMode) (err error) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(rel), "."+path.Base(rel)+".dax-fetch-"+hex.EncodeToString(nonce[:]))
	f, err := clone.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = clone.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return clone.Rename(tmp, rel)
}

// jsonMember is one member of a JSON object: its key and its value's bytes.
type jsonMember struct {
	key string
	raw json.RawMessage
}

// objectMembers returns the members of b, a JSON object, in their order. A
// value that is not an object, or a text that is not one JSON value, is an
// error.
func objectMembers(b []byte) ([]jsonMember, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errNotObject
	}
	var out []jsonMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errNotObject
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out = append(out, jsonMember{key: key, raw: raw})
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errNotObject
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errNotObject
	}
	return out, nil
}

// mergeFields returns the clone's JSON object cur with the members named in
// members taken from the scratch object scr. A member scr lacks is removed
// from cur, and a member cur lacks is appended at the end, in scr's order.
// Every other member keeps its place and its value. Values are re-indented at
// the clone's indentation, and the clone's trailing newline, if any, is kept.
// rel names the file in the errors.
func mergeFields(rel string, cur, scr []byte, members []string) ([]byte, error) {
	curM, err := objectMembers(cur)
	if err != nil {
		return nil, fmt.Errorf("%s in the clone: %w", rel, err)
	}
	scrM, err := objectMembers(scr)
	if err != nil {
		return nil, fmt.Errorf("%s in the fetch's scratch copy: %w", rel, err)
	}
	listed := make(map[string]bool, len(members))
	for _, m := range members {
		listed[m] = true
	}
	fromScratch := make(map[string]json.RawMessage, len(scrM))
	for _, m := range scrM {
		fromScratch[m.key] = m.raw
	}
	var out []jsonMember
	decided := map[string]bool{}
	for _, m := range curM {
		if !listed[m.key] {
			out = append(out, m)
			continue
		}
		if decided[m.key] {
			continue // a repeated listed member is dropped, its first copy decides
		}
		decided[m.key] = true
		if v, ok := fromScratch[m.key]; ok {
			out = append(out, jsonMember{key: m.key, raw: v})
		}
	}
	added := map[string]bool{}
	for _, m := range scrM {
		if listed[m.key] && !decided[m.key] && !added[m.key] {
			added[m.key] = true
			out = append(out, jsonMember{key: m.key, raw: fromScratch[m.key]})
		}
	}
	unit := indentOf(cur)
	var buf bytes.Buffer
	if len(out) == 0 {
		buf.WriteString("{}")
	} else {
		buf.WriteByte('{')
		for i, m := range out {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString("\n" + unit)
			key, err := encodeKey(m.key)
			if err != nil {
				return nil, err
			}
			buf.Write(key)
			buf.WriteString(": ")
			if err := json.Indent(&buf, m.raw, unit, unit); err != nil {
				return nil, fmt.Errorf("%s: the value of %q: %w", rel, m.key, err)
			}
		}
		buf.WriteString("\n}")
	}
	if bytes.HasSuffix(cur, []byte("\n")) {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// indentOf is the indentation of the first key of cur that is indented, the
// unit one nesting level adds. A file with no indented key uses two spaces.
func indentOf(cur []byte) string {
	for _, line := range bytes.Split(cur, []byte("\n")) {
		rest := bytes.TrimLeft(line, " \t")
		if len(rest) < len(line) && len(rest) > 0 && rest[0] == '"' {
			return string(line[:len(line)-len(rest)])
		}
	}
	return "  "
}

// encodeKey is the JSON text of the object key k, without HTML escaping.
func encodeKey(k string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(k); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
