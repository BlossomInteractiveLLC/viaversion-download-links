package scraper

import (
	"os"
	"path/filepath"
	"strings"
)

// PruneMissing deletes the project files of jobs that no longer exist on the
// CI server and returns the removed names. The list of live job names comes
// from the same request that drives an update, so a removed job is only
// pruned when Jenkins itself no longer advertises it. The build history stays
// in git, and the file is recreated if the job comes back.
func PruneMissing(dir string, live []string) ([]string, error) {
	// An empty job list means something is wrong with the response, not that
	// every job was deleted: never wipe the whole directory.
	if len(live) == 0 {
		return nil, nil
	}

	known := make(map[string]bool, len(live))
	for _, name := range live {
		known[name] = true
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if known[name] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}
	return removed, nil
}
