// Package config reads DRED's configuration from a JSON file, then lets
// environment variables override it (decision 12). Secrets belong in the
// environment: DRED_PROVIDER_<NAME>_CLIENT_SECRET.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Provider is one sign-in provider.
type Provider struct {
	Name         string   `json:"name"`  // URL segment and identity namespace, e.g. "bezgelor"
	Label        string   `json:"label"` // button text
	Type         string   `json:"type"`  // "oidc" or "github"
	Issuer       string   `json:"issuer,omitempty"`
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	// GitHub (OAuth 2, not OIDC): endpoints, overridable for tests.
	AuthURL  string `json:"auth_url,omitempty"`
	TokenURL string `json:"token_url,omitempty"`
	UserURL  string `json:"user_url,omitempty"`
}

// Bezgelor holds the optional Bezgelor features (decision 11).
type Bezgelor struct {
	Enabled   bool   `json:"enabled"`
	PortalURL string `json:"portal_url,omitempty"`
}

// GitHub is how DRED reads linked GitHub repositories (decision 13).
type GitHub struct {
	API   string `json:"api,omitempty"`   // default https://api.github.com
	Token string `json:"token,omitempty"` // optional, read-only; raises GitHub's rate limit (DRED_GITHUB_TOKEN)
}

// Actions pins the trusted native builder on GitHub Actions. These are public identifiers.
type Actions struct {
	Repository   string `json:"repository"`    // owner/repository, in GitHub's own spelling
	RepositoryID int64  `json:"repository_id"` // gh api repos/OWNER/REPOSITORY --jq .id
}

var (
	actionsRepo = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)
	runID       = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

// RunID reports whether id looks like a GitHub Actions workflow run ID.
func RunID(id string) bool { return runID.MatchString(id) }

// Forge is DRED's own Forgejo (spec section 7), on its own origin.
type Forge struct {
	URL   string `json:"url,omitempty"`   // e.g. https://git.dred.example.org; empty: no forge
	Token string `json:"token,omitempty"` // an administrator's access token (DRED_FORGE_TOKEN)
	Org   string `json:"org,omitempty"`   // the organisation holding project repositories; default "projects"
	// Sign-in: DRED is the forge's OpenID provider. The forge's authentication
	// source is named SourceName, uses client "forge" with ClientSecret, and has
	// id SourceID in Forgejo (forgejo admin auth list); DRED makes forge accounts on it.
	ClientSecret string `json:"client_secret,omitempty"` // DRED_FORGE_CLIENT_SECRET
	SourceName   string `json:"source_name,omitempty"`   // default "DRED"
	SourceID     int64  `json:"source_id,omitempty"`     // DRED_FORGE_SOURCE_ID
	// Builds (spec 7): a signed tag pushed to a project's repository is built
	// by DRED's own workflow in the private organisation BuildOrg, on runners
	// with the label BuildLabel. The forge signs its tag webhooks with HookSecret.
	HookSecret string `json:"hook_secret,omitempty"` // DRED_FORGE_HOOK_SECRET; empty: no builds
	BuildOrg   string `json:"build_org,omitempty"`   // default "dred-ci"
	BuildLabel string `json:"build_label,omitempty"` // default "dred-build"
	// NativeLabel names the runners of native mod builds (spec 1.4), whose
	// image holds the pinned native toolchain (Meson, Ninja, MinGW-w64, Wine).
	NativeLabel string `json:"native_label,omitempty"` // default "dred-native"
	// NativeCommand dispatches a mirrored native build. Reads one JSON object on stdin.
	NativeCommand []string `json:"native_command,omitempty"`
	Actions       *Actions `json:"actions,omitempty"`
	// MirrorHosts are the hosts a native mod's source may be mirrored from (spec 7.1).
	MirrorHosts []string `json:"mirror_hosts,omitempty"` // default github.com, codeberg.org
	// UnsignedTags builds tags without a verified signature: for tests only.
	UnsignedTags bool `json:"unsigned_tags,omitempty"`
}

// ForgeClientID is the client id the forge signs in to DRED with.
const ForgeClientID = "forge"

// RedirectURI is where DRED sends a forge sign-in back to.
func (f Forge) RedirectURI() string { return f.URL + "/user/oauth2/" + f.SourceName + "/callback" }

var discordHook = regexp.MustCompile(`(?i)^https://(?:(?:canary|ptb)\.)?discord(?:app)?\.com/api/(?:v[0-9]+/)?webhooks/([0-9]+)/[a-z0-9_-]+/?(?:\?[^#\s]*)?$`)

// Announce keeps public announcements and private moderation alerts separate.
type Announce struct {
	ModerationWebhook string `json:"moderation_webhook,omitempty"`
	DiscordWebhook    string `json:"discord_webhook,omitempty"` // a Discord channel webhook URL (DRED_DISCORD_WEBHOOK)
}

// Mail is the SMTP server DRED sends its notices through (spec 3.1). Empty
// SMTP: no mail is sent.
type Mail struct {
	SMTP     string `json:"smtp,omitempty"` // host:port
	From     string `json:"from,omitempty"` // noreply@example.org
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      string `json:"tls,omitempty"` // starttls (default), implicit or none
}

// Config is the whole configuration.
type Config struct {
	Listen         string     `json:"listen"`
	BaseURL        string     `json:"base_url"`
	DataDir        string     `json:"data_dir"`
	Database       string     `json:"database,omitempty"` // SQLite file; default <data_dir>/dred.db
	Postgres       string     `json:"postgres,omitempty"` // PostgreSQL URL; set, it replaces the SQLite file
	SiteName       string     `json:"site_name"`
	Providers      []Provider `json:"providers,omitempty"`
	LocalPasswords bool       `json:"local_passwords"`
	Admins         []string   `json:"admins,omitempty"` // "provider:subject", granted dred.admin at sign-in
	Bezgelor       Bezgelor   `json:"bezgelor"`
	OpenUploads    bool       `json:"open_uploads"` // any account with 2-step verification may create projects and upload (held for review as spec 3.4 says); off: staff only
	TrustProxy     bool       `json:"trust_proxy"`  // take the client address from X-Forwarded-For
	RatePerMinute  int        `json:"rate_per_minute"`
	MaxUploadMB    int        `json:"max_upload_mb"`
	GitHub         GitHub     `json:"github"`
	Announce       Announce   `json:"announce"`
	CheckLua       bool       `json:"check_lua,omitempty"`    // require luac5.1 syntax checks before accepting addons
	ScanCommand    []string   `json:"scan_command,omitempty"` // the antivirus command, the file on standard input (spec 3.4); empty: no scan
	Mail           Mail       `json:"mail"`
	SignerSocket   string     `json:"signer_socket,omitempty"` // unix socket of the signing service (spec 3.5); empty: releases are not signed
	Forge          Forge      `json:"forge"`
	ClaimsAgent    Agent      `json:"claims_agent"`
}

// Agent is who receives copyright claims (spec 3.7), shown on the claim form.
type Agent struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// LocalProvider is the reserved name of password accounts.
const LocalProvider = "local"

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

var sourceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,31}$`)

func defaults() Config {
	return Config{
		Listen:        "127.0.0.1:8080",
		BaseURL:       "http://localhost:8080",
		DataDir:       "data",
		SiteName:      "DRED",
		RatePerMinute: 120,
		MaxUploadMB:   20,
		GitHub:        GitHub{API: "https://api.github.com"},
	}
}

// Load reads path (if not empty) over the defaults, then the environment.
func Load(path string, getenv func(string) string) (Config, error) {
	c := defaults()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, err
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return Config{}, fmt.Errorf("config %s: %w", path, err)
		}
	}
	if err := c.applyEnv(getenv); err != nil {
		return Config{}, err
	}
	return c, c.validate()
}

func (c *Config) applyEnv(getenv func(string) string) error {
	str := map[string]*string{
		"DRED_LISTEN":              &c.Listen,
		"DRED_BASE_URL":            &c.BaseURL,
		"DRED_DATA_DIR":            &c.DataDir,
		"DRED_DATABASE":            &c.Database,
		"DRED_POSTGRES":            &c.Postgres,
		"DRED_SITE_NAME":           &c.SiteName,
		"DRED_GITHUB_API":          &c.GitHub.API,
		"DRED_GITHUB_TOKEN":        &c.GitHub.Token,
		"DRED_MODERATION_WEBHOOK":  &c.Announce.ModerationWebhook,
		"DRED_DISCORD_WEBHOOK":     &c.Announce.DiscordWebhook,
		"DRED_SIGNER_SOCKET":       &c.SignerSocket,
		"DRED_FORGE_URL":           &c.Forge.URL,
		"DRED_FORGE_TOKEN":         &c.Forge.Token,
		"DRED_FORGE_ORG":           &c.Forge.Org,
		"DRED_FORGE_CLIENT_SECRET": &c.Forge.ClientSecret,
		"DRED_FORGE_SOURCE_NAME":   &c.Forge.SourceName,
		"DRED_FORGE_HOOK_SECRET":   &c.Forge.HookSecret,
		"DRED_SMTP":                &c.Mail.SMTP,
		"DRED_MAIL_FROM":           &c.Mail.From,
		"DRED_SMTP_USER":           &c.Mail.Username,
		"DRED_SMTP_PASSWORD":       &c.Mail.Password,
		"DRED_SMTP_TLS":            &c.Mail.TLS,
		"DRED_CLAIMS_AGENT":        &c.ClaimsAgent.Name,
		"DRED_CLAIMS_EMAIL":        &c.ClaimsAgent.Email,
	}
	for k, p := range str {
		if v := getenv(k); v != "" {
			*p = v
		}
	}
	ints := map[string]*int{"DRED_RATE_PER_MINUTE": &c.RatePerMinute, "DRED_MAX_UPLOAD_MB": &c.MaxUploadMB}
	for k, p := range ints {
		if v := getenv(k); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return fmt.Errorf("%s: want a positive number, got %q", k, v)
			}
			*p = n
		}
	}
	if v := getenv("DRED_FORGE_SOURCE_ID"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("DRED_FORGE_SOURCE_ID: want a positive number, got %q", v)
		}
		c.Forge.SourceID = n
	}
	bools := map[string]*bool{"DRED_CHECK_LUA": &c.CheckLua, "DRED_LOCAL_PASSWORDS": &c.LocalPasswords, "DRED_TRUST_PROXY": &c.TrustProxy, "DRED_OPEN_UPLOADS": &c.OpenUploads, "DRED_BEZGELOR": &c.Bezgelor.Enabled}
	for k, p := range bools {
		if v := getenv(k); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s: want true or false, got %q", k, v)
			}
			*p = b
		}
	}
	if v := getenv("DRED_SCAN_COMMAND"); v != "" {
		c.ScanCommand = strings.Fields(v)
	}
	if v := getenv("DRED_ADMINS"); v != "" {
		c.Admins = nil
		for _, a := range strings.Split(v, ",") {
			if a = strings.TrimSpace(a); a != "" {
				c.Admins = append(c.Admins, a)
			}
		}
	}
	for i := range c.Providers {
		p := &c.Providers[i]
		key := "DRED_PROVIDER_" + strings.ToUpper(strings.ReplaceAll(p.Name, "-", "_")) + "_"
		for suffix, dst := range map[string]*string{"CLIENT_ID": &p.ClientID, "CLIENT_SECRET": &p.ClientSecret, "ISSUER": &p.Issuer} {
			if v := getenv(key + suffix); v != "" {
				*dst = v
			}
		}
		if p.Type == "github" {
			if p.AuthURL == "" {
				p.AuthURL = "https://github.com/login/oauth/authorize"
			}
			if p.TokenURL == "" {
				p.TokenURL = "https://github.com/login/oauth/access_token"
			}
			if p.UserURL == "" {
				p.UserURL = "https://api.github.com/user"
			}
		}
		if p.Label == "" {
			p.Label = p.Name
		}
	}
	return nil
}

func (c *Config) validate() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return fmt.Errorf("base_url %q: want an http(s) origin such as https://dred.example.org", c.BaseURL)
	}
	c.BaseURL = strings.TrimSuffix(c.BaseURL, "/")
	if c.DataDir == "" {
		return errors.New("data_dir is empty")
	}
	if strings.ContainsAny(c.Database, "?#") {
		return fmt.Errorf("database %q: a file path, without ? or #", c.Database)
	}
	if c.Postgres != "" {
		// The URL may hold a password: errors name the setting, never the value.
		if pu, err := url.Parse(c.Postgres); err != nil || (pu.Scheme != "postgres" && pu.Scheme != "postgresql") || (pu.Host == "" && pu.Query().Get("host") == "") {
			return errors.New("postgres: want a URL such as postgres://dred@127.0.0.1:5432/dred, or postgres:///dred?host=/run/postgresql for a local socket")
		}
		if c.Database != "" {
			return errors.New("database and postgres: set one, not both")
		}
	}
	if gu, err := url.Parse(c.GitHub.API); err != nil || (gu.Scheme != "http" && gu.Scheme != "https") || gu.Host == "" {
		return fmt.Errorf("github.api %q: want an http(s) URL", c.GitHub.API)
	}
	c.GitHub.API = strings.TrimSuffix(c.GitHub.API, "/")
	if c.Announce.DiscordWebhook != "" {
		// The webhook URL is a secret: errors name the setting, never the value.
		if wu, err := url.Parse(c.Announce.DiscordWebhook); err != nil || wu.Scheme != "https" || wu.Host == "" {
			return errors.New("announce.discord_webhook: want an https URL")
		}
	}
	if hook := c.Announce.ModerationWebhook; hook != "" {
		// Only a Discord webhook may receive details of unpublished releases.
		private := discordHook.FindStringSubmatch(hook)
		if private == nil {
			return errors.New("announce.moderation_webhook: want a private Discord webhook URL")
		}
		if public := discordHook.FindStringSubmatch(c.Announce.DiscordWebhook); public != nil && public[1] == private[1] {
			return errors.New("announce.moderation_webhook: use a separate private webhook")
		}
	}
	seen := map[string]bool{}
	for _, p := range c.Providers {
		if !nameRe.MatchString(p.Name) {
			return fmt.Errorf("provider name %q: lower case letters, digits and dashes", p.Name)
		}
		if p.Name == LocalProvider {
			return fmt.Errorf("provider name %q is reserved for password accounts", p.Name)
		}
		if seen[p.Name] {
			return fmt.Errorf("provider %q configured twice", p.Name)
		}
		seen[p.Name] = true
		switch p.Type {
		case "oidc":
			if iu, err := url.Parse(p.Issuer); err != nil || iu.Scheme == "" || iu.Host == "" {
				return fmt.Errorf("provider %q: issuer %q is not a URL", p.Name, p.Issuer)
			}
		case "github":
		default:
			return fmt.Errorf("provider %q: type %q, want oidc or github", p.Name, p.Type)
		}
		if p.ClientID == "" {
			return fmt.Errorf("provider %q: client_id is empty", p.Name)
		}
	}
	for _, a := range c.Admins {
		prov, sub, ok := strings.Cut(a, ":")
		if !ok || prov == "" || sub == "" {
			return fmt.Errorf("admins: %q, want provider:subject", a)
		}
	}
	if (c.ClaimsAgent.Name == "") != (c.ClaimsAgent.Email == "") || (c.ClaimsAgent.Email != "" && !strings.Contains(c.ClaimsAgent.Email, "@")) {
		return errors.New("claims_agent: a name and an email address, or neither")
	}
	if c.Mail.SMTP != "" {
		if _, _, err := net.SplitHostPort(c.Mail.SMTP); err != nil {
			return errors.New("mail.smtp: want host:port")
		}
		if !strings.Contains(c.Mail.From, "@") {
			return errors.New("mail.from: the sender's address is needed")
		}
		switch c.Mail.TLS {
		case "", "starttls", "implicit", "none":
		default:
			return errors.New("mail.tls: starttls, implicit or none")
		}
	}
	if ci := c.Forge.Actions; ci != nil {
		if c.Forge.URL == "" || len(c.Forge.NativeCommand) == 0 || !c.SecureCookies() || ci.RepositoryID <= 0 || !actionsRepo.MatchString(ci.Repository) {
			return errors.New("forge.actions: need HTTPS base URL, forge, native command, owner/repo repository and its numeric repository_id")
		}
	}
	if c.Forge.URL != "" {
		fu, err := url.Parse(c.Forge.URL)
		if err != nil || (fu.Scheme != "http" && fu.Scheme != "https") || fu.Host == "" || (fu.Path != "" && fu.Path != "/") || fu.RawQuery != "" {
			return fmt.Errorf("forge.url %q: want an http(s) origin such as https://git.dred.example.org", c.Forge.URL)
		}
		// Spec 5: repository content is written by authors, so it never shares DRED's origin.
		if strings.EqualFold(fu.Hostname(), u.Hostname()) {
			return errors.New("forge.url: the forge needs a host name of its own, not DRED's (spec 5)")
		}
		c.Forge.URL = strings.TrimSuffix(c.Forge.URL, "/")
		if c.Forge.Token == "" {
			return errors.New("forge.token: an administrator's token is needed when forge.url is set")
		}
		if c.Forge.Org == "" {
			c.Forge.Org = "projects"
		}
		if !nameRe.MatchString(c.Forge.Org) {
			return fmt.Errorf("forge.org %q: lower case letters, digits and dashes", c.Forge.Org)
		}
		if c.Forge.SourceName == "" {
			c.Forge.SourceName = "DRED"
		}
		if !sourceRe.MatchString(c.Forge.SourceName) {
			return fmt.Errorf("forge.source_name %q: letters, digits and dashes", c.Forge.SourceName)
		}
		if (c.Forge.ClientSecret == "") != (c.Forge.SourceID == 0) {
			return errors.New("forge.client_secret and forge.source_id: set both for forge sign-in, or neither")
		}
		if c.Forge.ClientSecret != "" && len(c.Forge.ClientSecret) < 32 {
			return errors.New("forge.client_secret: at least 32 characters")
		}
		if c.Forge.HookSecret != "" && len(c.Forge.HookSecret) < 32 {
			return errors.New("forge.hook_secret: at least 32 characters")
		}
		if c.Forge.BuildOrg == "" {
			c.Forge.BuildOrg = "dred-ci"
		}
		if !nameRe.MatchString(c.Forge.BuildOrg) || c.Forge.BuildOrg == c.Forge.Org {
			return fmt.Errorf("forge.build_org %q: lower case letters, digits and dashes, and not forge.org", c.Forge.BuildOrg)
		}
		if c.Forge.BuildLabel == "" {
			c.Forge.BuildLabel = "dred-build"
		}
		if !nameRe.MatchString(c.Forge.BuildLabel) {
			return fmt.Errorf("forge.build_label %q: lower case letters, digits and dashes", c.Forge.BuildLabel)
		}
		if len(c.Forge.NativeCommand) > 0 && strings.TrimSpace(c.Forge.NativeCommand[0]) == "" {
			return errors.New("forge.native_command: missing executable")
		}
		if len(c.Forge.MirrorHosts) == 0 {
			c.Forge.MirrorHosts = []string{"github.com", "codeberg.org"}
		}
		if c.Forge.NativeLabel == "" {
			c.Forge.NativeLabel = "dred-native"
		}
		if !nameRe.MatchString(c.Forge.NativeLabel) {
			return fmt.Errorf("forge.native_label %q: lower case letters, digits and dashes", c.Forge.NativeLabel)
		}
	}
	if len(c.ScanCommand) > 0 && strings.TrimSpace(c.ScanCommand[0]) == "" {
		return errors.New("scan_command: the first word is the program to run")
	}
	if c.RatePerMinute <= 0 || c.MaxUploadMB <= 0 {
		return errors.New("rate_per_minute and max_upload_mb must be positive")
	}
	return nil
}

// DatabasePath is the SQLite file.
func (c Config) DatabasePath() string {
	if c.Database != "" {
		return c.Database
	}
	return filepath.Join(c.DataDir, "dred.db")
}

// FilesDir is where release files are stored.
func (c Config) FilesDir() string { return filepath.Join(c.DataDir, "files") }

// AppDir is where the desktop app's own updates are put for DRED to serve: the
// feed, latest.json, and the files it names. It need not exist.
func (c Config) AppDir() string { return filepath.Join(c.DataDir, "app") }

// SecureCookies reports whether cookies carry the Secure flag.
func (c Config) SecureCookies() bool { return strings.HasPrefix(c.BaseURL, "https://") }
