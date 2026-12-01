package scraper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneMissing(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"Alive", "Dead", "Also Dead"} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Files that are not project files must be left alone.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := PruneMissing(dir, []string{"Alive"})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %v, want 2 files", removed)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("directory has %d entries, want 2", len(entries))
	}
	for _, name := range []string{"Alive.json", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should have been kept: %v", name, err)
		}
	}

	// Pruning twice is a no-op.
	removed, err = PruneMissing(dir, []string{"Alive"})
	if err != nil || len(removed) != 0 {
		t.Fatalf("second prune = %v, %v", removed, err)
	}

	// An empty job list must never wipe the directory.
	removed, err = PruneMissing(dir, nil)
	if err != nil || len(removed) != 0 {
		t.Fatalf("prune with no live jobs = %v, %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Alive.json")); err != nil {
		t.Errorf("Alive.json was removed: %v", err)
	}
}
