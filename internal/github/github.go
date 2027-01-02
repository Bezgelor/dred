// Package github reads a linked GitHub repository's releases (decision 13,
// the linked mode): what DRED needs to import a release, nothing more. It only
// reads, with an optional token for a higher rate limit.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Client talks to GitHub's REST API.
type Client struct {
	API   string // e.g. https://api.github.com
	Token string // optional
	HTTP  *http.Client
}

// Repo is owner/name on GitHub.
type Repo struct{ Owner, Name string }

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// URL is the repository's page.
func (r Repo) URL() string { return "https://github.com/" + r.String() }

var partRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

// ParseRepo takes a repository page such as https://github.com/owner/name
// (with or without .git or a trailing slash). Anything else is refused.
func ParseRepo(raw string) (Repo, error) {
	bad := fmt.Errorf("want a GitHub repository such as https://github.com/owner/name")
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || (u.Host != "github.com" && u.Host != "www.github.com") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return Repo{}, bad
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return Repo{}, bad
	}
	r := Repo{Owner: parts[0], Name: strings.TrimSuffix(parts[1], ".git")}
	if !partRe.MatchString(r.Owner) || !partRe.MatchString(r.Name) || r.Name == "." || r.Name == ".." {
		return Repo{}, bad
	}
	return r, nil
}

// Asset is a file attached to a release.
type Asset struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Digest      string `json:"digest"`
	DownloadURL string `json:"browser_download_url"`
}

// Release is one GitHub release.
type Release struct {
	ID          int64     `json:"id"`
	Tag         string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
}

// Zips are the release's .zip assets.
func (r Release) Zips() []Asset {
	var out []Asset
	for _, a := range r.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
			out = append(out, a)
		}
	}
	return out
}

// ErrNotFound: no such repository, or it is private.
var ErrNotFound = errors.New("github: repository not found")

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) get(ctx context.Context, u string, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "DRED")
	if c.Token != "" && strings.HasPrefix(u, c.API+"/") {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return c.client().Do(req)
}

// Releases lists the repository's newest releases (up to 30), drafts left out.
func (c *Client) Releases(ctx context.Context, r Repo) ([]Release, error) {
	u := c.API + "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name) + "/releases?per_page=30"
	resp, err := c.get(ctx, u, "application/vnd.github+json")
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, errors.New("github: rate limited; try again later")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("github: releases: HTTP %d", resp.StatusCode)
	}
	var all []Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&all); err != nil {
		return nil, fmt.Errorf("github: releases: %w", err)
	}
	out := all[:0]
	for _, rel := range all {
		if !rel.Draft {
			out = append(out, rel)
		}
	}
	return out, nil
}

// About is what a repository says of itself.
type About struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Homepage    string   `json:"homepage"`
	Language    string   `json:"language"`
	Topics      []string `json:"topics"`
	HasIssues   bool     `json:"has_issues"`
	Owner       struct {
		Login string `json:"login"`
	} `json:"owner"`
	License struct {
		SPDX string `json:"spdx_id"` // NOASSERTION when GitHub cannot tell
	} `json:"license"`
	Readme string `json:"-"` // as written; empty when there is none
}

// About reads a repository's description, licence, topics and README.
func (c *Client) About(ctx context.Context, r Repo) (About, error) {
	u := c.API + "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Name)
	resp, err := c.get(ctx, u, "application/vnd.github+json")
	if err != nil {
		return About{}, fmt.Errorf("github: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return About{}, ErrNotFound
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return About{}, errors.New("github: rate limited; try again later")
	case resp.StatusCode != http.StatusOK:
		return About{}, fmt.Errorf("github: repository: HTTP %d", resp.StatusCode)
	}
	var a About
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return About{}, fmt.Errorf("github: repository: %w", err)
	}
	// The README is a help, not a need: without it the rest still stands.
	if rd, err := c.get(ctx, u+"/readme", "application/vnd.github.raw+json"); err == nil {
		defer rd.Body.Close()
		if rd.StatusCode == http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(rd.Body, 256<<10))
			a.Readme = string(b)
		}
	}
	return a, nil
}

// ErrTooLarge: the asset is over the limit.
var ErrTooLarge = errors.New("github: file too large")

// Download fetches an asset, refusing more than limit bytes.
func (c *Client) Download(ctx context.Context, a Asset, limit int64) ([]byte, error) {
	if a.Size > limit {
		return nil, ErrTooLarge
	}
	if u, err := url.Parse(a.DownloadURL); err != nil || (u.Scheme != "https" && !strings.HasPrefix(a.DownloadURL, c.API)) {
		return nil, fmt.Errorf("github: asset URL %q refused", a.DownloadURL)
	}
	resp, err := c.get(ctx, a.DownloadURL, "application/octet-stream")
	if err != nil {
		return nil, fmt.Errorf("github: download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github: download: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("github: download: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// VersionFromTag drops a leading "v" from a tag ("v1.2.3" is version 1.2.3).
func VersionFromTag(tag string) string {
	if len(tag) > 1 && (tag[0] == 'v' || tag[0] == 'V') && tag[1] >= '0' && tag[1] <= '9' {
		return tag[1:]
	}
	return tag
}

// BuildNotes reads only release text. A release's target_commitish can be a
// branch, so resolve the exact tag (including annotated tags) to a commit.
func (c *Client) BuildNotes(ctx context.Context, r Repo, tag, commit string) (string, error) {
	base := c.API + "/repos/" + r.String()
	resp, err := c.get(ctx, base+"/releases/tags/"+url.PathEscape(tag), "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil // A git tag need not have release notes.
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: release: HTTP %d", resp.StatusCode)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return "", err
	}
	if rel.Draft || rel.Tag != tag || strings.TrimSpace(rel.Body) == "" {
		return "", nil
	}
	ref, err := c.get(ctx, base+"/commits/refs/tags/"+url.PathEscape(tag), "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	defer ref.Body.Close()
	if ref.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: commit: HTTP %d", ref.StatusCode)
	}
	sha, err := io.ReadAll(io.LimitReader(ref.Body, 64))
	if err != nil {
		return "", err
	}
	if len(commit) != 40 || strings.TrimSpace(string(sha)) != commit {
		return "", errors.New("github: tag does not match the built commit")
	}
	return rel.Body, nil
}
