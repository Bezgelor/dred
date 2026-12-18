// Package forge drives DRED's own Forgejo (spec section 7): the repository a
// project on the forge keeps its source in. DRED talks to Forgejo through its
// REST API with an administrator's token, never by linking Forgejo in.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	err := c.do(ctx, http.MethodGet, "/orgs/"+url.PathEscape(c.Org), nil, nil)
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	err = c.do(ctx, http.MethodPost, "/orgs", map[string]any{
		"username": c.Org, "visibility": "public", "repo_admin_change_team_access": false,
		"description": "Source of the projects on DRED",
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
	if err != nil && strings.Contains(err.Error(), "license") {
		// Forgejo knows only some SPDX ids as templates: start without one.
		err = c.do(ctx, http.MethodPost, "/orgs/"+url.PathEscape(c.Org)+"/repos", map[string]any{
			"name": name, "description": description, "private": private, "auto_init": true,
			"default_branch": "main", "readme": "Default",
		}, &r)
	}
	return r, err
}

// SetPrivate shows or hides a repository: private while its project is not public.
func (c *Client) SetPrivate(ctx context.Context, name string, private bool) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+url.PathEscape(c.Org)+"/"+url.PathEscape(name), map[string]any{"private": private}, nil)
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
