package scraper

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// buildPageSize is the number of builds requested in a single Jenkins API call.
// Jenkins caps the "builds" list at 100 entries regardless of the requested
// range, so larger values never help.
const buildPageSize = 100

// syncProject brings projects/<name>.json up to date.
//
// Fast path (the normal hourly run): a job gets at most a handful of new builds,
// so a single request returns the newest builds together with their artifacts.
// Only those new builds need per-artifact metadata (size, hash), which is
// fetched in parallel: 1 request for the build + 2 per artifact, instead of the
// 3 requests per build *and* 2 per artifact the old implementation needed.
//
// Slow path: builds that are missing entirely (first run, long outage) or that
// were stored without artifact metadata are fetched individually, again in
// parallel.
func syncProject(ctx context.Context, c *Client, name string, data *ProjectFile) error {
	latest, err := c.lastBuildNumber(ctx, name)
	if err != nil {
		return fmt.Errorf("last build: %w", err)
	}
	if latest <= 0 {
		return nil // job has never been built
	}

	lastKnown := data.PrevBuildNumber
	if len(data.Builds) > 0 {
		if n := data.Builds[len(data.Builds)-1].BuildNumber; n > lastKnown {
			lastKnown = n
		}
	}
	missing := max(latest-lastKnown, 0)

	// Remember which stored builds are incomplete, so that they can be fixed up
	// while the (few) new builds are fetched.
	known := make(map[int]*Build, len(data.Builds))
	for i := range data.Builds {
		known[data.Builds[i].BuildNumber] = &data.Builds[i]
	}

	// Number of newest builds to request in one call: all missing ones (+1 for
	// context) capped at the page size. The page always starts at the newest
	// build, so more than `missing` builds cannot be covered by one request;
	// a larger gap is filled by the per-build requests below.
	fetch := min(max(missing, 1)+1, buildPageSize)
	if fetch > latest {
		fetch = latest
	}

	recent, err := c.recentBuilds(ctx, name, fetch)
	if err != nil {
		return fmt.Errorf("recent builds: %w", err)
	}

	var newBuilds []*Build
	var stale []*Build
	covered := make(map[int]bool, len(recent))
	// Builds that Jenkins is still running have an incomplete artifact list.
	// They are neither stored nor counted as processed, so the next run picks
	// them up once they are finished.
	prev := latest
	for i := range recent {
		b := &recent[i]
		covered[b.BuildNumber] = true
		if b.building {
			if b.BuildNumber-1 < prev {
				prev = b.BuildNumber - 1
			}
			continue
		}
		if existing, ok := known[b.BuildNumber]; ok {
			if needsMetadata(existing) {
				stale = append(stale, existing)
			}
			continue
		}
		newBuilds = append(newBuilds, b)
	}

	// Builds in the gap that the bulk request did not return (because the gap is
	// larger than one page) are requested one by one.
	var missingNumbers []int
	for n := lastKnown + 1; n <= latest; n++ {
		if !covered[n] {
			missingNumbers = append(missingNumbers, n)
		}
	}

	total := len(newBuilds) + len(missingNumbers) + len(stale)
	if missing > 1 || total > 0 {
		fmt.Printf("%s: %d new build(s), %d to fetch (latest #%d)\n", name, missing, total, latest)
	}
	if total == 0 {
		// Nothing to fetch, but the stored file may still contain duplicates or
		// unsorted entries from older versions of this tool.
		data.Builds = mergeBuilds(data.Builds, nil)
		data.PrevBuildNumber = max(prev, lastKnown)
		return nil
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		done   int
		errs   []string
		added  []*Build
		report = func() {
			mu.Lock()
			done++
			n := done
			mu.Unlock()
			if total > 20 && n%20 == 0 {
				fmt.Printf("  %s: %d/%d\n", name, n, total)
			}
		}
	)

	// New builds already have their artifact list from the bulk request; only
	// size and hash are missing.
	for _, b := range newBuilds {
		wg.Add(1)
		go func(b *Build) {
			defer wg.Done()
			b.Artifacts = c.fillArtifactMetadata(ctx, b.Artifacts)
			b.finalize()
			report()
		}(b)
	}

	for _, number := range missingNumbers {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			defer report()
			b, err := c.build(ctx, name, number)
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("#%d: %v", number, err))
				mu.Unlock()
				return
			}
			if b == nil || b.building {
				return // deleted, or still running: retried on the next run
			}
			b.Artifacts = c.fillArtifactMetadata(ctx, b.Artifacts)
			b.finalize()
			mu.Lock()
			added = append(added, b)
			mu.Unlock()
		}(number)
	}

	// Stored entries that lack size/hash (written by an older version or by a
	// run that was interrupted): refresh them from the server.
	for _, b := range stale {
		wg.Add(1)
		go func(b *Build) {
			defer wg.Done()
			defer report()
			fresh, err := c.build(ctx, name, b.BuildNumber)
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("#%d: %v", b.BuildNumber, err))
				mu.Unlock()
				return
			}
			if fresh == nil {
				return
			}
			fresh.Artifacts = c.fillMissingMetadata(ctx, fresh.Artifacts, b.Artifacts)
			fresh.finalize()
			mu.Lock()
			*b = *fresh
			mu.Unlock()
		}(b)
	}

	wg.Wait()

	if len(errs) > 0 {
		fmt.Printf("  %s: %d request(s) failed: %s\n", name, len(errs), strings.Join(errs[:min(len(errs), 3)], "; "))
		// Do not advance prev_build_number past failures: the next run retries
		// them, because they stay missing from the stored build list.
	}

	newBuilds = append(newBuilds, added...)
	data.Builds = mergeBuilds(data.Builds, newBuilds)
	// Only advance the checkpoint when everything was fetched; otherwise the next
	// run retries the missing builds (they are still absent from the stored list).
	if len(errs) == 0 {
		data.PrevBuildNumber = max(prev, lastKnown)
	}
	return nil
}

// needsMetadata reports whether a stored build lacks size or hash information.
// A build without any artifacts (failed or skipped build) has nothing to fetch.
func needsMetadata(b *Build) bool {
	for _, a := range b.Artifacts {
		if a.Size == 0 || a.Hash == "" {
			return true
		}
	}
	return false
}

// mergeBuilds adds builds to the stored list, replacing entries with the same
// build number, and returns the list sorted by build number with one entry per
// build. Older versions of this tool could store a build twice (the same build
// number fetched concurrently, sometimes once empty), so duplicates are
// collapsed here too, keeping the entry that holds the most information.
func mergeBuilds(existing []Build, added []*Build) []Build {
	index := make(map[int]int, len(existing)+len(added))
	merged := make([]Build, 0, len(existing)+len(added))
	for _, b := range existing {
		if i, ok := index[b.BuildNumber]; ok {
			if richer(b, merged[i]) {
				merged[i] = b
			}
			continue
		}
		index[b.BuildNumber] = len(merged)
		merged = append(merged, b)
	}
	for _, b := range added {
		if i, ok := index[b.BuildNumber]; ok {
			merged[i] = *b
			continue
		}
		index[b.BuildNumber] = len(merged)
		merged = append(merged, *b)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].BuildNumber < merged[j].BuildNumber
	})
	return merged
}

// richer reports whether a carries more information than b: more artifacts, and
// as a tie-breaker more known hashes.
func richer(a, b Build) bool {
	if len(a.Artifacts) != len(b.Artifacts) {
		return len(a.Artifacts) > len(b.Artifacts)
	}
	hashes := func(b Build) (n int) {
		for _, art := range b.Artifacts {
			if art.Hash != "" {
				n++
			}
		}
		return n
	}
	return hashes(a) > hashes(b)
}
