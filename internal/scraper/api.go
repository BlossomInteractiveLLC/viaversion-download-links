package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

const userAgent = "viaversion-download-links (+https://github.com/BlossomInteractiveLLC/viaversion-download-links)"

// The Jenkins API only supports a subset of the remote API query language, so
// every request asks for exactly the fields that are needed. Requests are small
// (a few hundred bytes) and answered by Jenkins in ~0.8 s, which is dominated by
// Cloudflare round trips rather than by payload size.

const treeLastBuild = "/api/json?tree=lastBuild%5Bnumber%5D"

const treeBuild = "/api/json?tree=number,building,artifacts%5BfileName,relativePath%5D,changeSet%5Bitems%5BcommitId%5D%5D"

const treeBuilds = "/api/json?tree=builds%5Bnumber,building,artifacts%5BfileName,relativePath%5D,changeSet%5Bitems%5BcommitId%5D%5D%5D"

// maxBuildsPerRequest is the most builds Jenkins returns for one request (it
// silently caps the range at 100 on ci.viaversion.com).
const maxBuildsPerRequest = 100

type jenkinsJobList struct {
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

type jenkinsLastBuild struct {
	LastBuild *struct {
		Number int `json:"number"`
	} `json:"lastBuild"`
}

type jenkinsArtifact struct {
	FileName     string `json:"fileName"`
	RelativePath string `json:"relativePath"`
}

type jenkinsBuild struct {
	Number    int               `json:"number"`
	Building  bool              `json:"building"`
	Artifacts []jenkinsArtifact `json:"artifacts"`
	ChangeSet struct {
		Items []struct {
			CommitID string `json:"commitId"`
		} `json:"items"`
	} `json:"changeSet"`
}

type jenkinsBuildList struct {
	Builds []jenkinsBuild `json:"builds"`
}

// projectNames returns the name of every job on the CI server.
func (c *Client) ProjectNames(ctx context.Context) ([]string, error) {
	body, err := c.getJSON(ctx, "https://ci.viaversion.com/api/json?tree=jobs%5Bname%5D")
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	var list jenkinsJobList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	names := make([]string, 0, len(list.Jobs))
	for _, job := range list.Jobs {
		names = append(names, job.Name)
	}
	return names, nil
}

// lastBuildNumber returns the number of the most recent build of a job.
func (c *Client) lastBuildNumber(ctx context.Context, name string) (int, error) {
	body, err := c.getJSON(ctx, jobURL(name)+treeLastBuild)
	if err != nil {
		return 0, err
	}
	var last jenkinsLastBuild
	if err := json.Unmarshal(body, &last); err != nil {
		return 0, fmt.Errorf("%s: parse last build: %w", name, err)
	}
	if last.LastBuild == nil {
		return 0, nil // job has never been built
	}
	return last.LastBuild.Number, nil
}

// recentBuilds returns up to limit of the newest builds of a job in a single
// request. Jenkins returns them newest first, which is what is needed for both
// incremental and full updates.
func (c *Client) recentBuilds(ctx context.Context, name string, limit int) ([]Build, error) {
	if limit <= 0 {
		return nil, nil
	}
	tree := fmt.Sprintf("%s{0,%d}", treeBuilds, limit)
	body, err := c.getJSON(ctx, jobURL(name)+tree)
	if err != nil {
		return nil, err
	}
	var list jenkinsBuildList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("%s: parse builds: %w", name, err)
	}
	builds := make([]Build, 0, len(list.Builds))
	for _, raw := range list.Builds {
		builds = append(builds, buildFromJenkins(name, raw))
	}
	return builds, nil
}

// build fetches a single build, or returns nil when the build does not exist.
func (c *Client) build(ctx context.Context, name string, number int) (*Build, error) {
	body, err := c.getJSON(ctx, fmt.Sprintf("%s/%d%s", jobURL(name), number, treeBuild))
	if err == errNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raw jenkinsBuild
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("%s #%d: parse build: %w", name, number, err)
	}
	if raw.Number == 0 {
		raw.Number = number
	}
	build := buildFromJenkins(name, raw)
	return &build, nil
}

// buildFromJenkins converts the artifact listing of a build.
func buildFromJenkins(jobName string, raw jenkinsBuild) Build {
	artifacts := make([]Artifact, 0, len(raw.Artifacts))
	for _, a := range raw.Artifacts {
		artifacts = append(artifacts, Artifact{
			URL:      fmt.Sprintf("%s/%d/artifact/%s", jobURL(jobName), raw.Number, a.RelativePath),
			FileName: a.FileName,
		})
	}
	commitIDs := make([]string, 0, len(raw.ChangeSet.Items))
	for _, item := range raw.ChangeSet.Items {
		commitIDs = append(commitIDs, item.CommitID)
	}
	return Build{
		BuildNumber: raw.Number,
		Artifacts:   artifacts,
		building:    raw.Building,
		commits:     commitIDs,
	}
}

func jobURL(name string) string {
	return baseURL + url.PathEscape(name)
}
