package scraper

import "testing"

func TestVersionFromFilename(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		commits []string
		want    string
	}{
		{"snapshot with commit", "ViaVersion-5.12.4-SNAPSHOT.jar", []string{"4116f444d6140f25a94d93006479e1a7e3fe1571"}, "4116f44"},
		{"snapshot without commit", "ViaVersion-5.12.4-SNAPSHOT.jar", nil, "5.12.4"},
		{"release", "ViaBackwards-5.4.0.jar", nil, "5.4.0"},
		{"no dash", "ViaNBT.jar", nil, ""},
		{"short commit", "ViaProxy-3.5.0-SNAPSHOT.jar", []string{"a44a92e"}, "a44a92e"},
	}
	for _, tt := range tests {
		if got := versionFromFilename(tt.file, tt.commits); got != tt.want {
			t.Errorf("%s: versionFromFilename(%q) = %q, want %q", tt.name, tt.file, got, tt.want)
		}
	}
}

func TestNewBuildSortsBySizeAndUsesSmallest(t *testing.T) {
	artifacts := []Artifact{
		{FileName: "ViaProxy-3.5.0-SNAPSHOT.jar", Size: 51_188_543},
		{FileName: "ViaProxy-3.5.0-SNAPSHOT-sources.jar", Size: 300_000},
		{FileName: "ViaProxy-3.5.0-SNAPSHOT+java8.jar", Size: 53_264_244},
	}
	b := Build{BuildNumber: 972, Artifacts: artifacts, commits: []string{"a44a92e94af0be9e937ef7b300172df2e74d2ced"}}
	b.finalize()
	if b.Version != "a44a92e" {
		t.Errorf("version = %q, want a44a92e", b.Version)
	}
	if got := b.Artifacts[0].FileName; got != "ViaProxy-3.5.0-SNAPSHOT-sources.jar" {
		t.Errorf("smallest artifact first, got %q", got)
	}
}

func TestFirstHexMD5(t *testing.T) {
	page := `<div data-crumb-value="d92ee51bfff203cc2fff427133f75d5562cdc4820b8d2580652bbf3fcfaad83d">` +
		`start of main content --> No matching record found ` +
		`<a tooltip="10af546118dc9e559e12ef6de2098c1e" href="/">10af5461</a>`
	if got := firstHexMD5(page); got != "d92ee51bfff203cc2fff427133f75d55" {
		t.Fatalf("firstHexMD5 over whole page = %q", got)
	}
	idx := indexOf(page, "start of main content")
	if got := firstHexMD5(page[idx:]); got != "10af546118dc9e559e12ef6de2098c1e" {
		t.Fatalf("firstHexMD5 after marker = %q, want 10af546118dc9e559e12ef6de2098c1e", got)
	}
}

func TestFirstHexMD5IgnoresShortRuns(t *testing.T) {
	if got := firstHexMD5("abcdef0123xyz 00112233445566778899aabbccddeeff"); got != "00112233445566778899aabbccddeeff" {
		t.Fatalf("got %q", got)
	}
}

func TestMergeBuilds(t *testing.T) {
	// Build 3 appears twice in the stored list (an old race bug): the entry with
	// artifacts must win. The added build 3 replaces it because it is newer data.
	existing := []Build{
		{BuildNumber: 1, Artifacts: []Artifact{}},
		{BuildNumber: 3, Artifacts: []Artifact{}},
		{BuildNumber: 3, Version: "0.4+3", Artifacts: []Artifact{{FileName: "a.jar", Hash: "h", Size: 1}}},
	}
	added := []*Build{
		{BuildNumber: 2, Artifacts: []Artifact{}},
		{BuildNumber: 3, Version: "updated", Artifacts: []Artifact{}},
	}
	got := mergeBuilds(existing, added)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	for i, want := range []int{1, 2, 3} {
		if got[i].BuildNumber != want {
			t.Fatalf("got[%d].BuildNumber = %d, want %d", i, got[i].BuildNumber, want)
		}
	}
	if got[2].Version != "updated" {
		t.Errorf("existing build not replaced: %+v", got[2])
	}
	if got[2].Artifacts == nil || len(got[2].Artifacts) != 0 {
		t.Errorf("artifacts of the replaced build = %v, want empty slice", got[2].Artifacts)
	}

	// Without a replacement, the richer duplicate is kept.
	got = mergeBuilds(existing[:3], nil)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[1].Version != "0.4+3" || len(got[1].Artifacts) != 1 {
		t.Errorf("duplicate collapsed wrongly: %+v", got[1])
	}
}

func TestNeedsMetadata(t *testing.T) {
	if needsMetadata(&Build{}) {
		t.Error("build without artifacts has nothing to fetch")
	}
	if !needsMetadata(&Build{Artifacts: []Artifact{{Size: 1}}}) {
		t.Error("build without hash needs metadata")
	}
	if needsMetadata(&Build{Artifacts: []Artifact{{Size: 1, Hash: "x"}}}) {
		t.Error("complete build does not need metadata")
	}
}

func TestNewestArtifacts(t *testing.T) {
	builds := []Build{
		{BuildNumber: 1, Artifacts: []Artifact{{FileName: "old.jar", Size: 1}}},
		{BuildNumber: 2, Artifacts: []Artifact{}},
	}
	got, files, ok := newestArtifacts(builds)
	if !ok || got.BuildNumber != 1 || len(files) != 1 {
		t.Fatalf("newestArtifacts = %+v, %v, %v; want build 1", got, files, ok)
	}

	// Sources/javadoc are only used when nothing else exists.
	builds = []Build{{BuildNumber: 3, Artifacts: []Artifact{
		{FileName: "x-sources.jar", Size: 1},
		{FileName: "x.jar", Size: 2},
	}}}
	_, files, ok = newestArtifacts(builds)
	if !ok || len(files) != 1 || files[0].FileName != "x.jar" {
		t.Fatalf("files = %v, want only x.jar", files)
	}

	if _, _, ok := newestArtifacts(nil); ok {
		t.Error("no build has artifacts")
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
