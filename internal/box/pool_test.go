package box

import (
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
)

// TestPoolSize is the number of workers a pool of repositories runs: one per
// CPU, at most poolMax, and at least one.
func TestPoolSize(t *testing.T) {
	for _, tc := range []struct {
		cpus, want int
	}{
		{cpus: 0, want: 1},
		{cpus: 1, want: 1},
		{cpus: 3, want: 3},
		{cpus: poolMax, want: poolMax},
		{cpus: 64, want: poolMax},
	} {
		if got := poolSizeFor(tc.cpus); got != tc.want {
			t.Errorf("poolSizeFor(%d) = %d, want %d", tc.cpus, got, tc.want)
		}
	}
	if got := poolSize(); got < 1 || got > poolMax {
		t.Errorf("poolSize() = %d, want between 1 and %d", got, poolMax)
	}
}

// TestForEach is forEach over n indices on several workers, with the calls at
// the indices in fail failing. Each index runs at most once, and the error
// each call gives is kept at its index. With stop, the indices that ran are a
// prefix of [0, n), and a failing index that is reached is among them.
func TestForEach(t *testing.T) {
	for _, tc := range []struct {
		name    string
		n       int
		workers int
		fail    []int // ascending
		stop    bool
	}{
		{name: "no indices", n: 0, workers: 4},
		{name: "one worker", n: 20, workers: 1, fail: []int{4, 9}},
		{name: "several workers", n: 20, workers: 4, fail: []int{4, 9}},
		{name: "the most workers", n: 20, workers: poolMax, fail: []int{4, 9}},
		{name: "a worker count below one runs one", n: 5, workers: 0},
		{name: "every index runs when none fails, stop or not", n: 20, workers: 4, stop: true},
		{name: "stop after a failure", n: 20, workers: 4, fail: []int{4, 9}, stop: true},
		{name: "stop with the first index failing", n: 20, workers: 1, fail: []int{0}, stop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := make([]atomic.Int32, tc.n)
			errs := forEach(tc.n, tc.workers, tc.stop, func(i int) error {
				runs[i].Add(1)
				if slices.Contains(tc.fail, i) {
					return fmt.Errorf("index %d failed", i)
				}
				return nil
			})
			if len(errs) != tc.n {
				t.Fatalf("forEach gave %d errors, want %d", len(errs), tc.n)
			}
			ran := 0
			for i := range runs {
				got := runs[i].Load()
				if got > 1 {
					t.Errorf("index %d ran %d times", i, got)
				}
				if got == 1 {
					ran++
				}
				if want := got == 1 && slices.Contains(tc.fail, i); (errs[i] != nil) != want {
					t.Errorf("index %d: error = %v, want a failure: %t", i, errs[i], want)
				}
			}
			if !tc.stop && ran != tc.n {
				t.Errorf("%d of %d indices ran, want all", ran, tc.n)
			}
			for i := range ran {
				if runs[i].Load() != 1 {
					t.Errorf("index %d did not run, though %d indices ran and they should be the first %d", i, ran, ran)
				}
			}
			if tc.stop && len(tc.fail) > 0 && errs[tc.fail[0]] == nil {
				t.Errorf("the failure at %d was not reached", tc.fail[0])
			}
		})
	}
}

// TestFirstError is the first non-nil error in index order, or nil.
func TestFirstError(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	for _, tc := range []struct {
		name string
		errs []error
		want error
	}{
		{name: "none", errs: []error{nil, nil}},
		{name: "one", errs: []error{nil, a, nil}, want: a},
		{name: "the first in order", errs: []error{nil, a, b}, want: a},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstError(tc.errs); got != tc.want {
				t.Errorf("firstError = %v, want %v", got, tc.want)
			}
		})
	}
}
