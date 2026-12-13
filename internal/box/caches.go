package box

// This file makes a box's caches from the ecosystems: for a walked tree, the
// entries that apply, each cache as an overlay of its host directory, the
// variables the box sets, the tmpfs directories the caches need, and the
// notes a session is told. It mounts nothing itself: Ensure, RunArgs and the
// session take what it returns in a later part.

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CacheSet is what the ecosystems give a box.
type CacheSet struct {
	Applied   []string          // ecosystem names that apply, sorted
	Mounts    []Mount           // one overlay mount per cache, Target = the cache's At
	Overlays  []Overlay         // the overlays made, in the same order
	Env       []string          // "NAME=value", sorted by name, no duplicate names
	Tmpfs     []string          // directories strictly between Home and an At under Home, sorted, no duplicates
	ReadRoots []string          // the At of each mounted cache with ReadRoot, sorted
	Versions  map[string]string // ecosystem name -> first line of its Version command's host output
	Notes     []string
}

// CacheInput is what PrepareCaches works from.
type CacheInput struct {
	Box       string                      // the box's name, for overlay volume names
	StateDir  string                      // the box's state directory
	Next      int                         // the first overlay number to use (after PrepareClone's)
	Tree      Tree                        // the walked tree
	Forbidden []string                    // the project dir and every repository's git directory
	HostHome  string                      // the daemon's home directory
	Lookup    func(string) (string, bool) // os.LookupEnv in production
	Run       HostRun                     // RunOnHost in production
}

// envValue is a variable the box sets, with the ecosystem that set it first.
type envValue struct {
	value string
	eco   string
}

// PrepareCaches works out which of ecos apply to in.Tree and makes their
// caches into overlays, in the box's state directory's overlays directory,
// which PrepareClone uses too. The overlays are numbered from in.Next, and
// the next free number is returned with the set. An ecosystem applies when
// its files are in the project's directory or in a repository's; the
// entries are taken in name order. On an error from MakeOverlay the error is
// returned with an empty set: the overlays made so far are not returned, so
// the caller removes them by the box's label with RemoveOverlays, as it does
// for PrepareClone's. A cache that cannot be resolved, or is refused, is a
// note and is not mounted; the entry's own variables and version still apply.
func (c *Client) PrepareCaches(ctx context.Context, ecos map[string]Ecosystem, in CacheInput) (CacheSet, int, error) {
	set := CacheSet{Versions: map[string]string{}}
	n := in.Next
	var (
		envs    = map[string]envValue{}
		tmpfs   = map[string]bool{}
		mounted = map[string]bool{} // the At of each cache mounted so far
	)
	setEnv := func(eco, name, value string) {
		prev, ok := envs[name]
		if !ok {
			envs[name] = envValue{value: value, eco: eco}
			return
		}
		if prev.value != value {
			set.Notes = append(set.Notes, fmt.Sprintf("%s: %s wants %s, %s set %s", name, eco, value, prev.eco, prev.value))
		}
	}
	for _, eco := range sortedNames(ecos) {
		e := ecos[eco]
		if !appliesTo(in.Tree, e) {
			continue
		}
		set.Applied = append(set.Applied, eco)
		for _, k := range sortedNames(e.Env) {
			setEnv(eco, k, e.Env[k])
		}
		env := MinimalEnv(e, in.Lookup)
		caches, err := ResolveCaches(ctx, in.Run, e, env)
		if err != nil {
			set.Notes = append(set.Notes, fmt.Sprintf("%s: caches not mounted: %v", eco, err))
		}
		for _, rc := range caches {
			if err := CheckCache(rc, in.HostHome, in.Forbidden); err != nil {
				set.Notes = append(set.Notes, fmt.Sprintf("%s cache %s: not mounted: %v", eco, rc.Name, err))
				continue
			}
			if mounted[rc.At] {
				set.Notes = append(set.Notes, fmt.Sprintf("%s cache %s: not mounted: the box already has a cache at %s", eco, rc.Name, rc.At))
				continue
			}
			lower := rc.Host
			if rc.Missing {
				lower = filepath.Join(in.StateDir, "cache-lower", eco+"-"+rc.Name)
				if err := os.MkdirAll(lower, 0o700); err != nil {
					return CacheSet{}, in.Next, fmt.Errorf("box: cache %s of %s: %w", rc.Name, eco, err)
				}
			}
			ov, err := c.MakeOverlay(ctx, in.Box, lower, filepath.Join(in.StateDir, "overlays"), n)
			if err != nil {
				return CacheSet{}, in.Next, err
			}
			n++
			mounted[rc.At] = true
			set.Overlays = append(set.Overlays, ov)
			set.Mounts = append(set.Mounts, Mount{Volume: true, Source: ov.Volume, Target: rc.At})
			if rc.Env != "" {
				setEnv(eco, rc.Env, rc.At)
			}
			if rc.ReadRoot {
				set.ReadRoots = append(set.ReadRoots, rc.At)
			}
			if within(Home, rc.At) {
				for d := filepath.Dir(rc.At); within(Home, d); d = filepath.Dir(d) {
					tmpfs[d] = true
				}
			}
		}
		if e.Version != nil {
			out, err := runEmpty(ctx, in.Run, e.Version, env)
			if err != nil {
				set.Notes = append(set.Notes, fmt.Sprintf("%s: %s failed on this machine: %v", eco, strings.Join(e.Version, " "), err))
			} else {
				set.Versions[eco] = firstLine(out)
			}
		}
	}
	for _, k := range sortedNames(envs) {
		set.Env = append(set.Env, k+"="+envs[k].value)
	}
	set.Tmpfs = slices.Sorted(maps.Keys(tmpfs))
	slices.Sort(set.ReadRoots)
	return set, n, nil
}

// appliesTo reports whether e's files are in the project's directory or in
// one of the repositories' (their paths are absolute).
func appliesTo(tree Tree, e Ecosystem) bool {
	if Detect(tree.Project, e) {
		return true
	}
	for _, r := range tree.Repos {
		if Detect(r.Path, e) {
			return true
		}
	}
	return false
}
