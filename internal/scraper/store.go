package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SyncOne brings dir/<name>.json up to date.
//
// The file is read, updated with the new builds and written back only when its
// content changed.
func SyncOne(ctx context.Context, c *Client, dir, name string) error {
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

// FilterNames returns the names of all that appear in the comma separated list.
func FilterNames(all []string, list string) []string {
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
