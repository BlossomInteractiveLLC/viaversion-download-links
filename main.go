package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BlossomInteractiveLLC/viaversion-download-links/internal/scraper"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	dir := flag.String("dir", "projects", "directory containing one JSON file per project")
	concurrency := flag.Int("concurrency", 8, "number of projects to update in parallel")
	timeout := flag.Duration("timeout", 30*time.Minute, "overall timeout")
	only := flag.String("only", "", "comma separated list of project names to update (default: all)")
	listLinks := flag.Bool("links", false, "print a Markdown table with the newest download link of every project instead of updating")
	outFile := flag.String("o", "", "write the -links table to this file instead of stdout")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	if *listLinks {
		out := io.Writer(os.Stdout)
		if *outFile != "" {
			f, err := os.Create(*outFile)
			if err != nil {
				return err
			}
			defer f.Close()
			out = f
		}
		return scraper.WriteLinks(ctx, out, *dir)
	}

	started := time.Now()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	c := scraper.NewClient()
	names, err := c.ProjectNames(ctx)
	if err != nil {
		return err
	}
	if *only != "" {
		names = scraper.FilterNames(names, *only)
		if len(names) == 0 {
			return fmt.Errorf("no matching project in %q", *only)
		}
	}
	sort.Strings(names)
	fmt.Printf("updating %d project(s)\n", len(names))

	// Jobs removed from the CI keep a stale file in the directory, whose links
	// all 404. They are pruned, but only when every job is being updated:
	// -only intentionally touches a subset of the directory.
	if *only == "" {
		removed, err := scraper.PruneMissing(*dir, names)
		if err != nil {
			return err
		}
		if len(removed) > 0 {
			fmt.Printf("removed %d dead project(s): %s\n", len(removed), strings.Join(removed, ", "))
		}
	}

	// Projects are independent, so updating a few in parallel keeps the run
	// short. The per-request concurrency inside a project is capped by the
	// client's semaphore.
	workers := *concurrency
	if workers > len(names) {
		workers = len(names)
	}
	if workers < 1 {
		workers = 1
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures []string
	)
	jobs := make(chan string)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for name := range jobs {
				if err := scraper.SyncOne(ctx, c, *dir, name); err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
					mu.Lock()
					failures = append(failures, name)
					mu.Unlock()
				}
			}
		}()
	}
	for _, name := range names {
		jobs <- name
	}
	close(jobs)
	wg.Wait()

	fmt.Printf("done in %s: %d updated, %d failed\n",
		time.Since(started).Round(time.Millisecond), len(names)-len(failures), len(failures))
	if len(failures) > 0 {
		sort.Strings(failures)
		// A job that disappeared from the server should not fail the whole run,
		// but a total failure must be visible in the Actions log.
		if len(failures) == len(names) {
			return fmt.Errorf("all projects failed: %s", strings.Join(failures, ", "))
		}
		fmt.Printf("failed: %s\n", strings.Join(failures, ", "))
	}
	return nil
}
