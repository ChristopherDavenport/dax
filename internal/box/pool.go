package box

// This file runs a box's per-repository work on a bounded pool. Branch-back,
// the fetches and the unpins each touch one repository's clone or the host's
// repository and no other, so the repositories are worked on side by side.
// Results are kept by index, so the order of the repositories is the order
// they were given in.

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// poolMax is the most repositories worked on at once.
const poolMax = 8

// poolSize is the number of workers a pool of repositories runs: one per CPU,
// at most poolMax, and at least one.
func poolSize() int {
	return poolSizeFor(runtime.NumCPU())
}

// poolSizeFor is poolSize for a machine with cpus CPUs.
func poolSizeFor(cpus int) int {
	return max(1, min(cpus, poolMax))
}

// forEach calls fn for each index in [0, n) on a pool of at most workers
// goroutines, and returns the error each call gave, by index (nil for a call
// that gave none). Indices are handed out in ascending order. With stop set,
// no index is handed out once a call has failed, so the indices that run are
// a prefix of [0, n) and every index below the lowest failing one has run.
// The calls already started always finish; none is cancelled.
func forEach(n, workers int, stop bool, fn func(i int) error) []error {
	errs := make([]error, n)
	var failed atomic.Bool
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(max(workers, 1), n) {
		wg.Go(func() {
			for i := range jobs {
				if err := fn(i); err != nil {
					errs[i] = err
					failed.Store(true)
				}
			}
		})
	}
	for i := range n {
		if stop && failed.Load() {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return errs
}

// firstError is the first non-nil error of errs, in index order, or nil.
func firstError(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
