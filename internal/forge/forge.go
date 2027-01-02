// Package forge drives DRED's own Forgejo (spec section 7): the repository a
// project on the forge keeps its source in. DRED talks to Forgejo through its
// REST API with an administrator's token, never by linking Forgejo in.
package forge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Client talks to one Forgejo instance.
type Client struct {
	URL   string // the forge's origin, e.g. https://git.dred.example.org
	Token string // an administrator's access token
	Org   string // the organisation that holds every project's repository
	HTTP  *http.Client
}

// Repo is a project's repository on the forge.
type Repo struct {
	Archived      bool   `json:"archived"`
	Private       bool   `json:"private"`
	FullName      string `json:"full_name"` // org/name
	HTMLURL       string `json:"html_url"`
	CloneURL      string `json:"clone_url"`
	SSHURL        string `json:"ssh_url"`
	DefaultBranch string `json:"default_branch"`
}

// ErrExists: a repository by that name is already on the forge.
var ErrExists = errors.New("forge: repository exists")

// ErrNotFound: no such repository or organisation.
var ErrNotFound = errors.New("forge: not found")

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// do sends one API request and decodes a JSON answer into out (if not nil).
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/api/v1"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "DRED")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "token "+c.Token)
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("forge: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		return ErrExists
	case resp.StatusCode >= 300:
		// Forgejo's message helps an operator; it never holds the token.
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("forge: %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// EnsureOrg makes the projects' organisation if it is not there yet.
func (c *Client) EnsureOrg(ctx context.Context) error {
	return c.ensureOrg(ctx, c.Org, "public", "Source of the projects on DRED")
}

func (c *Client) ensureOrg(ctx context.Context, org, visibility, description string) error {
	err := c.do(ctx, http.MethodGet, "/orgs/"+url.PathEscape(org), nil, nil)
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	err = c.do(ctx, http.MethodPost, "/orgs", map[string]any{
		"username": org, "visibility": visibility, "repo_admin_change_team_access": false,
		"description": description,
	}, nil)
	if errors.Is(err, ErrExists) {
		return nil
	}
	return err
}

// CreateRepo makes a project's repository, with a first commit so it can be
// cloned at once; private until its project is public. ErrExists: the name is taken.
func (c *Client) CreateRepo(ctx context.Context, name, description, license string, private bool) (Repo, error) {
	var r Repo
	err := c.do(ctx, http.MethodPost, "/orgs/"+url.PathEscape(c.Org)+"/repos", map[string]any{
		"name": name, "description": description, "private": private, "auto_init": true,
		"default_branch": "main", "readme": "Default", "license": license,
	}, &r)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "license") {
		// Forgejo knows only some SPDX ids as templates: start without one.
		err = c.do(ctx, http.MethodPost, "/orgs/"+url.PathEscape(c.Org)+"/repos", map[string]any{
			"name": name, "description": description, "private": private, "auto_init": true,
			"default_branch": "main", "readme": "Default",
		}, &r)
	}
	return r, err
}

// CreateMirror makes a read-only pull mirror of an outside repository
// (cloneURL, public) in the organisation, private until its project is public.
// Forgejo also syncs it on its own every mirrorInterval.
func (c *Client) CreateMirror(ctx context.Context, name, cloneURL, description string, private bool) (Repo, error) {
	var r Repo
	err := c.do(ctx, http.MethodPost, "/repos/migrate", map[string]any{
		"clone_addr": cloneURL, "repo_name": name, "repo_owner": c.Org, "service": "git", "mirror": true,
		"mirror_interval": mirrorInterval, "private": private, "description": description,
	}, &r)
	return r, err
}

const mirrorInterval = "8h0m0s"

// SyncMirror asks the forge to pull a mirror now; the pull itself runs after
// the call returns.
func (c *Client) SyncMirror(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name)+"/mirror-sync", nil, nil)
}

// SetPrivate shows or hides a repository: private while its project is not public.
func (c *Client) SetPrivate(ctx context.Context, name string, private bool) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name), map[string]any{"private": private}, nil)
}

// SetArchive changes both settings together so an archived repository can
// still be read. Check Forgejo applied the request before advertising success.
func (c *Client) SetArchive(ctx context.Context, name string, archived, private bool) error {
	var repo Repo
	if err := c.do(ctx, http.MethodPatch, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name), map[string]bool{"archived": archived, "private": private}, &repo); err != nil {
		return err
	}
	if repo.FullName != c.Org+"/"+name || repo.Archived != archived || repo.Private != private {
		return errors.New("forge did not confirm repository settings")
	}
	return nil
}

// Repo reads a repository of the organisation. ErrNotFound: none by that name.
func (c *Client) Repo(ctx context.Context, name string) (Repo, error) {
	var r Repo
	err := c.do(ctx, http.MethodGet, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name), nil, &r)
	return r, err
}

// DeleteRepo removes a repository DRED made a moment ago and could not keep
// (its project was refused). Repositories with history are archived, never deleted.
func (c *Client) DeleteRepo(ctx context.Context, name string) error {
	err := c.do(ctx, http.MethodDelete, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Account is a forge account DRED makes for one of its own: signed in only
// through DRED (the authentication source SourceID, with DRED's user id as
// the login name), so it has no password of its own.
type Account struct {
	Handle   string
	Email    string
	UserID   int64 // DRED's
	SourceID int64
}

// EnsureUser makes the account if the forge does not have it yet.
func (c *Client) EnsureUser(ctx context.Context, a Account, password string) error {
	err := c.do(ctx, http.MethodGet, "/users/"+url.PathEscape(a.Handle), nil, nil)
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	err = c.do(ctx, http.MethodPost, "/admin/users", map[string]any{
		"username": a.Handle, "email": a.Email, "login_name": strconv.FormatInt(a.UserID, 10), "source_id": a.SourceID,
		"password": password, "must_change_password": false, "send_notify": false, "visibility": "public",
	}, nil)
	return err
}

// SetLoginProhibited stops (or allows again) a banned account's forge sign-in.
func (c *Client) SetLoginProhibited(ctx context.Context, a Account, prohibited bool) error {
	return c.do(ctx, http.MethodPatch, "/admin/users/"+url.PathEscape(a.Handle), map[string]any{
		"login_name": strconv.FormatInt(a.UserID, 10), "source_id": a.SourceID, "prohibit_login": prohibited,
	}, nil)
}

// AddCollaborator gives an owner write access to a project's repository.
func (c *Client) AddCollaborator(ctx context.Context, repo, handle string) error {
	return c.do(ctx, http.MethodPut, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/collaborators/"+url.PathEscape(handle),
		map[string]any{"permission": "write"}, nil)
}

// RemoveCollaborator takes a former owner's access away.
func (c *Client) RemoveCollaborator(ctx context.Context, repo, handle string) error {
	err := c.do(ctx, http.MethodDelete, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/collaborators/"+url.PathEscape(handle), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Version is the forge's version, which also proves the token works.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	err := c.do(ctx, http.MethodGet, "/version", nil, &v)
	return v.Version, err
}

// --- Builds (spec 7) ----------------------------------------------------------

// BuilderRepo is the repository in the build organisation that holds DRED's
// build workflow. Only the forge's administrators can change it, so what a
// build runs is DRED's, never an author's.
const BuilderRepo = "builder"

// BuildWorkflow is the workflow file's name in BuilderRepo.
const BuildWorkflow = "build.yml"

// EnsureBuilder makes the private build organisation, its builder repository
// and its workflow files (name to content), and brings each up to date.
func (c *Client) EnsureBuilder(ctx context.Context, org string, workflows map[string]string) error {
	if err := c.ensureOrg(ctx, org, "private", "DRED's builds"); err != nil {
		return err
	}
	base := "/repos/" + url.PathEscape(org) + "/" + BuilderRepo
	err := c.do(ctx, http.MethodGet, base, nil, nil)
	if errors.Is(err, ErrNotFound) {
		err = c.do(ctx, http.MethodPost, "/orgs/"+url.PathEscape(org)+"/repos", map[string]any{
			"name": BuilderRepo, "description": "DRED's build workflow", "private": true, "auto_init": true, "default_branch": "main",
		}, nil)
	}
	if err != nil {
		return err
	}
	names := make([]string, 0, len(workflows))
	for name := range workflows {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := c.ensureFile(ctx, base+"/contents/.forgejo/workflows/"+name, workflows[name]); err != nil {
			return fmt.Errorf("workflow %s: %w", name, err)
		}
	}
	return nil
}

func (c *Client) ensureFile(ctx context.Context, path, workflow string) error {
	var cur struct {
		SHA     string `json:"sha"`
		Content string `json:"content"`
	}
	content := base64.StdEncoding.EncodeToString([]byte(workflow))
	switch err := c.do(ctx, http.MethodGet, path, nil, &cur); {
	case errors.Is(err, ErrNotFound):
		return c.do(ctx, http.MethodPost, path, map[string]any{"content": content, "message": "DRED's build workflow"}, nil)
	case err != nil:
		return err
	}
	if old, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(cur.Content, "\n", "")); err == nil && string(old) == workflow {
		return nil
	}
	return c.do(ctx, http.MethodPut, path, map[string]any{"content": content, "sha": cur.SHA, "message": "Update DRED's build workflow"}, nil)
}

// EnsureHook points the projects' organisation's push webhook at hookURL,
// signed with secret, making or updating it.
func (c *Client) EnsureHook(ctx context.Context, hookURL, secret string) error {
	base := "/orgs/" + url.PathEscape(c.Org) + "/hooks"
	var hooks []struct {
		ID     int64 `json:"id"`
		Config struct {
			URL string `json:"url"`
		} `json:"config"`
	}
	if err := c.do(ctx, http.MethodGet, base, nil, &hooks); err != nil {
		return err
	}
	body := map[string]any{"type": "forgejo", "active": true, "events": []string{"push"},
		"config": map[string]string{"url": hookURL, "content_type": "json", "secret": secret}}
	for _, h := range hooks {
		if h.Config.URL == hookURL {
			return c.do(ctx, http.MethodPatch, base+"/"+strconv.FormatInt(h.ID, 10), body, nil)
		}
	}
	return c.do(ctx, http.MethodPost, base, body, nil)
}

// Tag is a tag of a project's repository, as the build needs it.
type Tag struct {
	Name        string
	CommitSHA   string
	Signed      bool   // an annotated tag whose signature the forge verified
	Reason      string // why it is not, in the forge's words
	SignerEmail string // the forge account address the verified key belongs to
	Annotated   bool
	Message     string // annotation of the tag, never the commit message
}

// Tag reads a tag of a project's repository and whether its signature verifies.
func (c *Client) Tag(ctx context.Context, repo, name string) (Tag, error) {
	base := "/repos/" + url.PathEscape(c.Org) + "/" + url.PathEscape(repo)
	var t struct {
		Name   string `json:"name"`
		ID     string `json:"id"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.do(ctx, http.MethodGet, base+"/tags/"+url.PathEscape(name), nil, &t); err != nil {
		return Tag{}, err
	}
	out := Tag{Name: t.Name, CommitSHA: t.Commit.SHA}
	if t.ID == "" || t.ID == t.Commit.SHA {
		out.Reason = "a lightweight tag"
		return out, nil
	}
	var a struct {
		Message      string `json:"message"`
		Verification struct {
			Verified bool   `json:"verified"`
			Reason   string `json:"reason"`
			Signer   *struct {
				Email string `json:"email"`
			} `json:"signer"`
		} `json:"verification"`
	}
	if err := c.do(ctx, http.MethodGet, base+"/git/tags/"+url.PathEscape(t.ID), nil, &a); err != nil {
		return Tag{}, err
	}
	out.Message = a.Message
	out.Annotated, out.Signed, out.Reason = true, a.Verification.Verified, a.Verification.Reason
	if a.Verification.Signer != nil {
		out.SignerEmail = a.Verification.Signer.Email
	}
	return out, nil
}

// OnBranch reports whether commit is on branch: comparing branch with it
// finds no commit that branch lacks.
func (c *Client) OnBranch(ctx context.Context, repo, branch, commit string) (bool, error) {
	var cmp struct {
		TotalCommits int `json:"total_commits"`
	}
	err := c.do(ctx, http.MethodGet, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/compare/"+url.PathEscape(branch)+"..."+url.PathEscape(commit), nil, &cmp)
	return err == nil && cmp.TotalCommits == 0, err
}

// InHistory reports whether commit is among the newest max commits of
// branch. It is for mirrors, whose compare API is closed (a mirror has no pull
// requests, which Forgejo's compare needs).
func (c *Client) InHistory(ctx context.Context, repo, branch, commit string, max int) (bool, error) {
	for page, seen := 1, 0; seen < max; page++ {
		var cs []struct {
			SHA string `json:"sha"`
		}
		q := url.Values{"sha": {branch}, "limit": {"50"}, "page": {strconv.Itoa(page)}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
		if err := c.do(ctx, http.MethodGet, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/commits?"+q.Encode(), nil, &cs); err != nil {
			return false, err
		}
		for _, x := range cs {
			if x.SHA == commit {
				return true, nil
			}
		}
		if len(cs) == 0 {
			return false, nil
		}
		seen += len(cs)
	}
	return false, nil
}

// Archive streams the .tar.gz of a commit of a project's repository. The caller closes it.
func (c *Client) Archive(ctx context.Context, repo, commit string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/api/v1/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/archive/"+url.PathEscape(commit)+".tar.gz", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DRED")
	req.Header.Set("Authorization", "token "+c.Token)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("forge: archive: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("forge: archive: %s", resp.Status)
	}
	return resp.Body, nil
}

// Dispatch starts one of DRED's build workflows (a file name in the builder
// repository of org) with inputs, and returns the forge's run id.
func (c *Client) Dispatch(ctx context.Context, org, workflow string, inputs map[string]string) (int64, error) {
	var run struct {
		ID int64 `json:"id"`
	}
	err := c.do(ctx, http.MethodPost, "/repos/"+url.PathEscape(org)+"/"+BuilderRepo+"/actions/workflows/"+url.PathEscape(workflow)+"/dispatches",
		map[string]any{"ref": "main", "inputs": inputs, "return_run_info": true}, &run)
	return run.ID, err
}

// File reads a small file of a project's repository at a commit. ErrNotFound: no such file.
func (c *Client) File(ctx context.Context, repo, path, commit string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/api/v1/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(repo)+"/raw/"+path+"?ref="+url.QueryEscape(commit), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DRED")
	req.Header.Set("Authorization", "token "+c.Token)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("forge: file: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("forge: file: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// ReleaseNotes reads only the public release description for this tag.
// The forge API uses an administrator token and may also return drafts.
func (c *Client) ReleaseNotes(ctx context.Context, repo, tag string) (string, error) {
	var r struct {
		Tag   string `json:"tag_name"`
		Body  string `json:"body"`
		Draft bool   `json:"draft"`
	}
	path := "/repos/" + url.PathEscape(c.Org) + "/" + url.PathEscape(repo) + "/releases/tags/" + url.PathEscape(tag)
	if err := c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
		return "", err
	}
	if r.Draft || r.Tag != tag {
		return "", nil
	}
	return r.Body, nil
}
