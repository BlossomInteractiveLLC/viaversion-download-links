package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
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
		return writeLinks(ctx, out, *dir)
	}

	started := time.Now()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	c := newClient()
	names, err := c.projectNames(ctx)
	if err != nil {
		return err
	}
	if *only != "" {
		names = filterNames(names, *only)
		if len(names) == 0 {
			return fmt.Errorf("no matching project in %q", *only)
		}
	}
	sort.Strings(names)
	fmt.Printf("updating %d project(s)\n", len(names))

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
				if err := syncOne(ctx, c, *dir, name); err != nil {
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

func syncOne(ctx context.Context, c *client, dir, name string) error {
	path := filepath.Join(dir, name+".json")

	data := &ProjectFile{Builds: []Build{}}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, data); err != nil {
			return fmt.Errorf("%s: corrupt file: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := syncProject(ctx, c, name, data); err != nil {
		return err
	}
	if len(data.Builds) == 0 {
		return nil // job without builds yet
	}
	return writeJSON(path, data)
}

// writeJSON writes the same layout the previous implementation produced with
// json.dump(..., indent=4): four spaces, no trailing newline. Unchanged files
// therefore stay byte-identical, so the hourly commits only contain real
// changes. The file is replaced atomically.
func writeJSON(path string, v *ProjectFile) error {
	if v.Builds == nil {
		v.Builds = []Build{}
	}
	var compact bytes.Buffer
	enc := json.NewEncoder(&compact)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	// The encoder appends a newline; the original files do not have one.
	source := bytes.TrimSuffix(compact.Bytes(), []byte("\n"))

	var out bytes.Buffer
	if err := json.Indent(&out, source, "", "    "); err != nil {
		return err
	}

	// Skip the write when nothing changed: the hourly job then leaves mtimes
	// alone and git sees no diff at all.
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, out.Bytes()) {
		return nil
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func filterNames(all []string, list string) []string {
	keep := make(map[string]bool)
	for _, name := range strings.Split(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			keep[name] = true
		}
	}
	var out []string
	for _, name := range all {
		if keep[name] {
			out = append(out, name)
		}
	}
	return out
}
