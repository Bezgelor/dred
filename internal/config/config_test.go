package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load("", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:8080" || c.BaseURL != "http://localhost:8080" || c.DataDir != "data" || c.MaxUploadMB != 20 {
		t.Fatalf("defaults: %+v", c)
	}
	if c.DatabasePath() != filepath.Join("data", "dred.db") || c.FilesDir() != filepath.Join("data", "files") {
		t.Fatalf("paths: %s %s", c.DatabasePath(), c.FilesDir())
	}
	if c.SecureCookies() {
		t.Error("http base URL must not set Secure cookies")
	}
}

func TestFileAndEnvironment(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "dred.json")
	os.WriteFile(file, []byte(`{
		"listen": ":9000",
		"base_url": "https://dred.example.org",
		"data_dir": "/var/lib/dred",
		"site_name": "DRED test",
		"local_passwords": true,
		"admins": ["local:kaihanga"],
		"bezgelor": {"enabled": true, "portal_url": "https://portal.example.org"},
		"providers": [
			{"name": "bezgelor", "label": "Bezgelor", "type": "oidc", "issuer": "https://portal.example.org", "client_id": "dred"},
			{"name": "github", "label": "GitHub", "type": "github", "client_id": "gh"}
		]
	}`), 0o600)
	c, err := Load(file, env(map[string]string{
		"DRED_LISTEN":                          "127.0.0.1:7000",
		"DRED_PROVIDER_BEZGELOR_CLIENT_SECRET": "s3cret",
		"DRED_PROVIDER_GITHUB_CLIENT_SECRET":   "gh-secret",
		"DRED_ADMINS":                          "bezgelor:42, local:kaihanga",
		"DRED_MAX_UPLOAD_MB":                   "5",
		"DRED_POSTGRES":                        "postgres://dred:pw@127.0.0.1:5432/dred",
	}))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		got, want any
	}{
		{"listen from env", c.Listen, "127.0.0.1:7000"},
		{"base from file", c.BaseURL, "https://dred.example.org"},
		{"secret from env", c.Providers[0].ClientSecret, "s3cret"},
		{"github secret", c.Providers[1].ClientSecret, "gh-secret"},
		{"github auth default", c.Providers[1].AuthURL, "https://github.com/login/oauth/authorize"},
		{"admins from env", strings.Join(c.Admins, ","), "bezgelor:42,local:kaihanga"},
		{"upload limit", c.MaxUploadMB, 5},
		{"secure cookies", c.SecureCookies(), true},
		{"bezgelor", c.Bezgelor.Enabled, true},
		{"local", c.LocalPasswords, true},
		{"postgres from env", c.Postgres, "postgres://dred:pw@127.0.0.1:5432/dred"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		name string
		json string
		env  map[string]string
		want string
	}{
		{"unknown field", `{"lisen": ":1"}`, nil, "unknown field"},
		{"bad base url", `{"base_url": "dred.example.org"}`, nil, "base_url"},
		{"base url with path", `{"base_url": "https://x.org/dred"}`, nil, "base_url"},
		{"bad provider name", `{"providers": [{"name": "Bez Gelor", "type": "oidc", "issuer": "https://i", "client_id": "c"}]}`, nil, "provider name"},
		{"reserved name", `{"providers": [{"name": "local", "type": "oidc", "issuer": "https://i", "client_id": "c"}]}`, nil, "reserved"},
		{"duplicate", `{"providers": [{"name": "a", "type": "oidc", "issuer": "https://i", "client_id": "c"}, {"name": "a", "type": "oidc", "issuer": "https://i", "client_id": "c"}]}`, nil, "twice"},
		{"unknown type", `{"providers": [{"name": "a", "type": "saml", "client_id": "c"}]}`, nil, "type"},
		{"oidc without issuer", `{"providers": [{"name": "a", "type": "oidc", "client_id": "c"}]}`, nil, "issuer"},
		{"no client id", `{"providers": [{"name": "a", "type": "oidc", "issuer": "https://i"}]}`, nil, "client_id"},
		{"bad admin", `{"admins": ["kaihanga"]}`, nil, "admins"},
		{"database path with query", `{"database": "x.db?_pragma=x"}`, nil, "database"},
		{"postgres not a url", `{"postgres": "host=x dbname=dred"}`, nil, "postgres"},
		{"postgres without a host", `{"postgres": "postgres:///dred"}`, nil, "postgres"},
		{"postgres and sqlite", `{"postgres": "postgres://h/dred", "database": "x.db"}`, nil, "not both"},
		{"github api not a url", `{"github": {"api": "api.github.com"}}`, nil, "github.api"},
		{"discord webhook over http", `{"announce": {"discord_webhook": "http://discord.com/api/webhooks/1/secret"}}`, nil, "announce.discord_webhook"},
		{"bad env number", `{}`, map[string]string{"DRED_MAX_UPLOAD_MB": "lots"}, "DRED_MAX_UPLOAD_MB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "c.json")
			os.WriteFile(file, []byte(tt.json), 0o600)
			_, err := Load(file, env(tt.env))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestGitHubAndAnnounce(t *testing.T) {
	c, err := Load("", env(map[string]string{"DRED_GITHUB_TOKEN": "ghp_x", "DRED_DISCORD_WEBHOOK": "https://discord.com/api/webhooks/1/s"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.GitHub.API != "https://api.github.com" || c.GitHub.Token != "ghp_x" || c.Announce.DiscordWebhook != "https://discord.com/api/webhooks/1/s" {
		t.Fatalf("got %+v %+v", c.GitHub, c.Announce)
	}
	_, err = Load("", env(map[string]string{"DRED_DISCORD_WEBHOOK": "http://x/secret-part"}))
	if err == nil || strings.Contains(err.Error(), "secret-part") {
		t.Fatalf("a bad webhook URL must be refused without echoing it: %v", err)
	}
}

func TestScanSignerAndOpenUploads(t *testing.T) {
	c, err := Load("", env(map[string]string{"DRED_SCAN_COMMAND": "clamscan --no-summary -", "DRED_SIGNER_SOCKET": "/run/dred-signer/sock", "DRED_OPEN_UPLOADS": "true"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.ScanCommand, "|") != "clamscan|--no-summary|-" || c.SignerSocket != "/run/dred-signer/sock" || !c.OpenUploads {
		t.Fatalf("%+v", c)
	}
	if c, _ := Load("", env(nil)); c.OpenUploads || c.ScanCommand != nil || c.SignerSocket != "" {
		t.Errorf("these are off by default: %+v", c)
	}
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(`{"scan_command": [" "]}`), 0o600)
	if _, err := Load(path, env(nil)); err == nil || !strings.Contains(err.Error(), "scan_command") {
		t.Errorf("a blank scan command: %v", err)
	}
}

func TestForge(t *testing.T) {
	c, err := Load("", env(map[string]string{"DRED_BASE_URL": "https://dred.example.org", "DRED_FORGE_URL": "https://git.dred.example.org/", "DRED_FORGE_TOKEN": "t0ken"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Forge.URL != "https://git.dred.example.org" || c.Forge.Org != "projects" || c.Forge.Token != "t0ken" || c.Forge.SourceName != "DRED" ||
		c.Forge.BuildOrg != "dred-ci" || c.Forge.BuildLabel != "dred-build" || c.Forge.HookSecret != "" {
		t.Fatalf("%+v", c.Forge)
	}
	c, err = Load("", env(map[string]string{"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_CLIENT_SECRET": strings.Repeat("s", 40), "DRED_FORGE_SOURCE_ID": "3"}))
	if err != nil || c.Forge.SourceID != 3 || c.Forge.RedirectURI() != "https://git.example.org/user/oauth2/DRED/callback" {
		t.Fatalf("sign-in: %+v %v", c.Forge, err)
	}
	for name, e := range map[string]map[string]string{
		"same host":           {"DRED_BASE_URL": "https://dred.example.org", "DRED_FORGE_URL": "https://dred.example.org:3000", "DRED_FORGE_TOKEN": "t"},
		"a path":              {"DRED_BASE_URL": "https://dred.example.org", "DRED_FORGE_URL": "https://dred.example.org/git", "DRED_FORGE_TOKEN": "t"},
		"no token":            {"DRED_FORGE_URL": "https://git.example.org"},
		"bad org":             {"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_ORG": "Not Ok"},
		"not a origin":        {"DRED_FORGE_URL": "git.example.org", "DRED_FORGE_TOKEN": "t"},
		"secret alone":        {"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_CLIENT_SECRET": strings.Repeat("s", 40)},
		"short secret":        {"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_CLIENT_SECRET": "short", "DRED_FORGE_SOURCE_ID": "1"},
		"bad source":          {"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_SOURCE_ID": "x"},
		"agent without email": {"DRED_CLAIMS_AGENT": "Kaihanga"},
		"agent bad email":     {"DRED_CLAIMS_AGENT": "Kaihanga", "DRED_CLAIMS_EMAIL": "nowhere"},
		"short hook":          {"DRED_FORGE_URL": "https://git.example.org", "DRED_FORGE_TOKEN": "t", "DRED_FORGE_HOOK_SECRET": "short"},
	} {
		if _, err := Load("", env(e)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "t0ken") {
			t.Errorf("%s: the error shows the token", name)
		}
	}
}

// The files docs/HOSTING.md installs: the settings load, database socket and all.
func TestDeployedConfig(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "deploy", "dred.json"), env(map[string]string{"DRED_PROVIDER_BEZGELOR_CLIENT_SECRET": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Postgres != "postgres:///dred?host=/run/postgresql" || !c.TrustProxy || c.OpenUploads || c.SignerSocket == "" || len(c.ScanCommand) == 0 {
		t.Errorf("deploy/dred.json: %+v", c)
	}
}

func TestModerationWebhook(t *testing.T) {
	const private = "https://discord.com/api/webhooks/456/privateValue"
	for _, tc := range []struct {
		hook string
		ok   bool
	}{
		{private, true}, {"", true}, {"http://discord.com/api/webhooks/456/privateValue", false}, {"https://example.com/api/webhooks/123/privateValue", false}, {"https://discord.com/api/webhooks/123/privateValue?wait=true", false},
	} {
		c, err := Load("", env(map[string]string{"DRED_MODERATION_WEBHOOK": tc.hook, "DRED_DISCORD_WEBHOOK": "https://discord.com/api/webhooks/123/publicValue"}))
		if tc.ok && (err != nil || c.Announce.ModerationWebhook != tc.hook) {
			t.Errorf("private webhook config: %v", err)
		}
		if !tc.ok && (err == nil || strings.Contains(err.Error(), "privateValue")) {
			t.Error("invalid or shared webhook must fail without disclosing the URL")
		}
	}
}

func TestCircleCIConfig(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789abc"
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"valid", nil},
		{"no dispatcher", func(c *Config) { c.Forge.NativeCommand = nil }},
		{"unsafe origin", func(c *Config) { c.BaseURL = "http://dred.example.org" }},
		{"issuer path", func(c *Config) { c.Forge.CircleCI.Org = "../other" }},
		{"no project", func(c *Config) { c.Forge.CircleCI.Project = "" }},
		{"wrong origin", func(c *Config) { c.Forge.CircleCI.Source = "github.com.invalid/user/repo" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load("", env(nil))
			if err != nil {
				t.Fatal(err)
			}
			c.BaseURL = "https://dred.example.org"
			c.Forge = Forge{URL: "https://git.example.org", Token: "test", NativeCommand: []string{"dispatch"}, CircleCI: &CircleCI{Org: id, Project: id, Source: "github.com/Example/dred"}}
			if tc.change != nil {
				tc.change(&c)
			}
			if err := c.validate(); (err != nil) != (tc.change != nil) {
				t.Fatalf("validate: %v", err)
			}
		})
	}
}
