package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// isAuxiliary reports whether an artifact is a sources/javadoc archive, which is
// not what people want to download when a real binary artifact exists.
func isAuxiliary(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "-sources") || strings.Contains(lower, "-javadoc")
}

// mainArtifacts returns the artifacts to advertise.
func mainArtifacts(artifacts []Artifact) []Artifact {
	var main, aux []Artifact
	for _, a := range artifacts {
		if isAuxiliary(a.FileName) {
			aux = append(aux, a)
			continue
		}
		main = append(main, a)
	}
	if len(main) > 0 {
		return main
	}
	return aux
}

// newestArtifacts returns the newest build that actually has artifacts. The
// newest build of a job is sometimes a failed one without artifacts, and older
// data can contain such a build as the last entry.
func newestArtifacts(builds []Build) (Build, []Artifact, bool) {
	for i := len(builds) - 1; i >= 0; i-- {
		if files := mainArtifacts(builds[i].Artifacts); len(files) > 0 {
			return builds[i], files, true
		}
	}
	return Build{}, nil, false
}

// writeLinks writes a Markdown table with the newest download link of every
// project: the newest build of the newest artifact of each job. Project files of
// jobs that no longer exist on the CI are skipped, so the table only contains
// links that work.
func WriteLinks(ctx context.Context, w io.Writer, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	// Only advertise jobs that still exist on the server, so the table never
	// links to artifacts that are gone. A failed lookup aborts the run instead of
	// publishing links that may 404.
	live := map[string]bool{}
	names, err := NewClient().ProjectNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		live[name] = true
	}

	type row struct {
		project string
		build   int
		version string
		files   []Artifact
	}
	var rows []row
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		project := strings.TrimSuffix(entry.Name(), ".json")
		if !live[project] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return err
		}
		var data ProjectFile
		if err := json.Unmarshal(raw, &data); err != nil {
			return fmt.Errorf("%s: %w", entry.Name(), err)
		}
		latest, files, ok := newestArtifacts(data.Builds)
		if !ok {
			continue
		}
		rows = append(rows, row{
			project: project,
			build:   latest.BuildNumber,
			version: latest.Version,
			files:   files,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].project < rows[j].project })

	fmt.Fprintln(w, "# Download links")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Link tải mới nhất của từng project trên [ViaVersion CI](https://ci.viaversion.com/).")
	fmt.Fprintln(w, "Bảng được cập nhật tự động mỗi giờ; toàn bộ lịch sử build nằm trong `projects/`.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Project | Build | Version | Download |")
	fmt.Fprintln(w, "| --- | --- | --- | --- |")
	for _, r := range rows {
		links := make([]string, 0, len(r.files))
		for _, a := range r.files {
			links = append(links, fmt.Sprintf("[%s](%s)", a.FileName, a.URL))
		}
		fmt.Fprintf(w, "| %s | #%d | %s | %s |\n", r.project, r.build, r.version, strings.Join(links, "<br>"))
	}
	return nil
}
