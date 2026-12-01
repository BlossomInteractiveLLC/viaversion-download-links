package scraper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const baseURL = "https://ci.viaversion.com/job/"

// maxConcurrency is the number of parallel Jenkins requests. Jenkins (and the
// Cloudflare in front of it) handle small bursts well; the original Python
// implementation used 32 threads, this keeps that behaviour.
const maxConcurrency = 32

var errNotFound = errors.New("not found")

// client is a small, connection-reusing Jenkins API client.
type Client struct {
	http *http.Client
	sem  chan struct{}
}

func NewClient() *Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 90 * time.Second,
		}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   maxConcurrency,
		MaxConnsPerHost:       maxConcurrency,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &Client{
		http: &http.Client{Transport: transport},
		sem:  make(chan struct{}, maxConcurrency),
	}
}

// get performs a GET request and returns the body. The body is only read
// completely when the status is 200, which keeps 404 responses (removed builds)
// cheap.
func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if strings.Contains(url, "api/json") {
		req.Header.Set("Accept", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
	}()

	switch {
	case resp.StatusCode == http.StatusOK:
		return io.ReadAll(resp.Body)
	case resp.StatusCode == http.StatusNotFound:
		return nil, errNotFound
	default:
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
}

// getJSON is get with a single retry for transient failures.
func (c *Client) getJSON(ctx context.Context, url string) ([]byte, error) {
	body, err := c.get(ctx, url)
	if err == nil || errors.Is(err, errNotFound) || ctx.Err() != nil {
		return body, err
	}
	select {
	case <-time.After(500 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.get(ctx, url)
}

// contentLength returns the size of an artifact via a HEAD request, or 0 when it
// is unknown.
func (c *Client) contentLength(ctx context.Context, url string) int64 {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	size, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	if err != nil || size < 0 {
		return 0
	}
	return size
}

// md5 returns the MD5 digest Jenkins recorded for an artifact, if available.
// Jenkins renders it on the artifact's fingerprint page; legacy pages do not
// expose it as JSON, so the first 32 hex characters of the page that follow the
// "main content" marker are used (the first match otherwise is the CSRF token in
// the page header).
func (c *Client) md5(ctx context.Context, artifactURL string) string {
	body, err := c.get(ctx, artifactURL+"/*fingerprint*/")
	if err != nil {
		return ""
	}
	page := string(body)
	if i := strings.Index(page, "start of main content"); i >= 0 {
		if hash := firstHexMD5(page[i:]); hash != "" {
			return hash
		}
	}
	return ""
}

// firstHexMD5 returns the first 32 character lower-case hex run in s.
func firstHexMD5(s string) string {
	run := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') {
			run++
			if run == 32 {
				return s[i-31 : i+1]
			}
			continue
		}
		run = 0
	}
	return ""
}

// fillArtifactMetadata fetches size and hash of all artifacts in parallel.
func (c *Client) fillArtifactMetadata(ctx context.Context, artifacts []Artifact) []Artifact {
	var wg sync.WaitGroup
	for i := range artifacts {
		wg.Add(1)
		go func(a *Artifact) {
			defer wg.Done()
			a.Size = c.contentLength(ctx, a.URL)
			a.Hash = c.md5(ctx, a.URL)
		}(&artifacts[i])
	}
	wg.Wait()
	return artifacts
}

// fillMissingMetadata fills size and hash only for artifacts that lack them,
// reusing the values already known in previous. Artifacts that Jenkins has no
// fingerprint record for keep an empty hash, so they are retried on the next run
// instead of being fetched again for every other artifact of the build.
func (c *Client) fillMissingMetadata(ctx context.Context, artifacts, previous []Artifact) []Artifact {
	known := make(map[string]Artifact, len(previous))
	for _, a := range previous {
		known[a.URL] = a
	}
	var wg sync.WaitGroup
	for i := range artifacts {
		a := &artifacts[i]
		if old, ok := known[a.URL]; ok {
			a.Size, a.Hash = old.Size, old.Hash
		}
		if a.Size != 0 && a.Hash != "" {
			continue
		}
		wg.Add(1)
		go func(a *Artifact) {
			defer wg.Done()
			if a.Size == 0 {
				a.Size = c.contentLength(ctx, a.URL)
			}
			if a.Hash == "" {
				a.Hash = c.md5(ctx, a.URL)
			}
		}(a)
	}
	wg.Wait()
	return artifacts
}
