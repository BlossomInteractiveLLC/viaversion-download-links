package scraper

import (
	"sort"
	"strings"
)

// Artifact is one downloadable file of a build.
//
// Field order matters: the JSON files in projects/ are committed to git on
// every run, so keeping the same order as the previous (Python) implementation
// keeps the diffs small.
type Artifact struct {
	URL      string `json:"url"`
	FileName string `json:"file_name"`
	Hash     string `json:"hash"`
	Size     int64  `json:"size"`
}

// Build is one Jenkins build of a job.
type Build struct {
	BuildNumber int        `json:"build_number"`
	Version     string     `json:"version"`
	Artifacts   []Artifact `json:"artifacts"`

	// building is true while Jenkins is still running the build. Such a build has
	// no complete artifact list yet, so it is never stored.
	building bool
	// commits holds the commit ids of the build, newest first. It is only kept in
	// memory: version needs it and it cannot be recomputed from the file name.
	commits []string
}

// ProjectFile is the content of projects/<name>.json.
type ProjectFile struct {
	Builds          []Build `json:"builds"`
	PrevBuildNumber int     `json:"prev_build_number"`
}

// versionFromFilename reproduces the version detection of the original
// implementation:
//
//	ViaVersion-5.12.4-SNAPSHOT.jar -> 5.12.4
//
// and, when the file name contains "SNAPSHOT" and the build has commits, the
// short commit id of the newest commit (e.g. 4116f44).
func versionFromFilename(fileName string, commitIDs []string) string {
	version := ""
	name := strings.TrimSuffix(fileName, ".jar")
	if parts := strings.Split(name, "-"); len(parts) > 1 {
		version = parts[1]
	}
	if strings.Contains(name, "SNAPSHOT") && len(commitIDs) > 0 {
		id := commitIDs[0]
		if len(id) > 7 {
			id = id[:7]
		}
		version = id
	}
	return version
}

// finalize sorts the artifacts by size and derives the version from the smallest
// one, which is what the original implementation did. It must run after the
// artifact sizes are known.
func (b *Build) finalize() {
	if b.Artifacts == nil {
		b.Artifacts = []Artifact{}
	}
	sortArtifactsBySize(b.Artifacts)
	if len(b.Artifacts) > 0 {
		b.Version = versionFromFilename(b.Artifacts[0].FileName, b.commits)
		return
	}
	b.Version = ""
}

// sortArtifactsBySize is a stable sort, like Python's list.sort, so artifacts of
// equal size keep the order Jenkins reported.
func sortArtifactsBySize(artifacts []Artifact) {
	sort.SliceStable(artifacts, func(i, j int) bool {
		return artifacts[i].Size < artifacts[j].Size
	})
}
