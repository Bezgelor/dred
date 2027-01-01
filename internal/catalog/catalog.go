// Package catalog holds DRED's domain types and the Store interface that every
// database backend implements (SQLite now, PostgreSQL later).
package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Errors a Store returns; callers compare with errors.Is.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("already exists")
	ErrDraftLimit = errors.New("unpublished project limit reached")
	ErrArchived   = errors.New("addon is archived")
	// ErrNameTaken: another project already has this name, ignoring case and spacing.
	ErrNameTaken = errors.New("name already used")
)

// Version is a strict MAJOR.MINOR.PATCH version (spec 1.1): no prerelease or
// build suffix; the channel says whether a release is a beta.
type Version struct {
	Major, Minor, Patch int
}

// ParseVersion parses a strict MAJOR.MINOR.PATCH version. Leading zeros,
// signs, prefixes and suffixes are refused.
func ParseVersion(s string) (Version, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("version %q: want MAJOR.MINOR.PATCH", s)
	}
	var n [3]int
	for i, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') {
			return Version{}, fmt.Errorf("version %q: bad number %q", s, p)
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return Version{}, fmt.Errorf("version %q: bad number %q", s, p)
			}
		}
		v, err := strconv.Atoi(p)
		if err != nil {
			return Version{}, fmt.Errorf("version %q: %w", s, err)
		}
		n[i] = v
	}
	return Version{n[0], n[1], n[2]}, nil
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Compare returns -1, 0 or 1.
func (v Version) Compare(o Version) int {
	for _, d := range [3]int{v.Major - o.Major, v.Minor - o.Minor, v.Patch - o.Patch} {
		if d < 0 {
			return -1
		}
		if d > 0 {
			return 1
		}
	}
	return 0
}

var projectIDRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// ValidProjectID reports whether id is a stable, URL-safe project id: lower
// case letters, digits and dashes, 1 to 64 characters, no dash at either end.
func ValidProjectID(id string) bool { return projectIDRe.MatchString(id) }

// Slugify makes a project id from a name: lower case ASCII letters and digits,
// every other run of characters one dash, at most 64 characters, cut at a dash
// where it can be. It returns "" when the name has no ASCII letter or digit.
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	s := b.String()
	if len(s) > 64 {
		s = s[:65]
		if i := strings.LastIndexByte(s, '-'); i > 0 {
			s = s[:i]
		} else {
			s = s[:64]
		}
	}
	return strings.Trim(s, "-")
}

// NameKey is the form of a project name that must be unique: lower case, with
// runs of white space as one space and none at the ends.
func NameKey(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }

// Kind is what a project carries.
type Kind string

const (
	KindAddon      Kind = "addon"
	KindModule     Kind = "module" // a Bezgelor feature (decision 11), off unless configured
	KindClientData Kind = "client-data"
	KindPlugin     Kind = "plugin"
	KindNative     Kind = "native" // a native client mod (spec 1.4); until DRED builds them, discovery listings only
)

func (k Kind) Valid() bool {
	return k == KindAddon || k == KindModule || k == KindNative || k == KindPlugin || k == KindClientData
}

// ProjectState is a project's visibility.
type ProjectState string

const (
	StateDraft    ProjectState = "draft"
	StateListed   ProjectState = "listed"
	StateHidden   ProjectState = "hidden"
	StateArchived ProjectState = "archived"
)

func (s ProjectState) Valid() bool {
	switch s {
	case StateDraft, StateListed, StateHidden, StateArchived:
		return true
	}
	return false
}

// Public reports whether anyone may see a project in this state.
func (s ProjectState) Public() bool { return s == StateListed || s == StateArchived }

// Channel is a release's channel.
type Channel string

const (
	ChannelRelease Channel = "release"
	ChannelBeta    Channel = "beta"
	ChannelAlpha   Channel = "alpha"
)

func (c Channel) Valid() bool { return c == ChannelRelease || c == ChannelBeta || c == ChannelAlpha }

// Channels in display order.
var Channels = []Channel{ChannelRelease, ChannelBeta, ChannelAlpha}

// ReleaseState is where a release is in its life.
type ReleaseState string

const (
	ReleaseChecking  ReleaseState = "checking"
	ReleaseHeld      ReleaseState = "held"
	ReleasePublished ReleaseState = "published"
	ReleaseWithdrawn ReleaseState = "withdrawn"
	// ReleaseDeleted: removed for law or malware (spec 3.2); its file is gone,
	// its record stays so the version is never used again.
	ReleaseDeleted ReleaseState = "deleted"
)

func (s ReleaseState) Valid() bool {
	switch s {
	case ReleaseChecking, ReleaseHeld, ReleasePublished, ReleaseWithdrawn, ReleaseDeleted:
		return true
	}
	return false
}

// DepType is a dependency's relation (CurseForge's types, spec 1.1).
type DepType string

const (
	DepRequired     DepType = "required"
	DepOptional     DepType = "optional"
	DepEmbedded     DepType = "embedded"
	DepIncompatible DepType = "incompatible"
)

func (d DepType) Valid() bool {
	switch d {
	case DepRequired, DepOptional, DepEmbedded, DepIncompatible:
		return true
	}
	return false
}

// Role is one of DRED's own roles (spec 3.1).
type Role string

const (
	RoleUnlimitedDrafts Role = "dred.unlimited_drafts"
	RolePublish         Role = "dred.publish"
	RoleModerate        Role = "dred.moderate"
	RoleAdmin           Role = "dred.admin"
)

func (r Role) Valid() bool {
	return r == RoleUnlimitedDrafts || r == RolePublish || r == RoleModerate || r == RoleAdmin
}

// IsStaff reports whether the roles include moderation or administration. In
// phase 1a only staff create projects and upload releases.
func IsStaff(roles []Role) bool {
	for _, r := range roles {
		if r == RoleModerate || r == RoleAdmin {
			return true
		}
	}
	return false
}

// HasRole reports whether roles contains r.
func HasRole(roles []Role, r Role) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

// User is a DRED account. It is never looked up by email.
type User struct {
	ID          int64
	DisplayName string
	Email       string
	CreatedAt   time.Time
	Banned      bool
	Handle      string // the account's name on the forge, chosen once (spec 7); empty until then
}

// Identity binds a provider's subject to a user. (Provider, Subject) is the
// key; two identities are joined only by an explicit link, never by email.
type Identity struct {
	Provider      string
	Subject       string
	UserID        int64
	Email         string
	EmailVerified bool
	CreatedAt     time.Time
}

// Session is a signed-in browser. Only the SHA-256 of the cookie token is kept.
// A pending session has passed the first step of a sign-in and waits for the
// second (a 2-step code); it signs nobody in until then.
type Session struct {
	TokenHash string
	UserID    int64
	CreatedAt time.Time
	ExpiresAt time.Time
	Pending   bool
}

// TwoStep is an account's 2-step verification (spec 3.1). It is on once
// confirmed; until then the secret is only offered for enrolment.
type TwoStep struct {
	UserID       int64
	Secret       string // base32, for the authenticator app
	CreatedAt    time.Time
	ConfirmedAt  time.Time // zero until the first code is accepted
	LastStep     int64     // the time step of the last code accepted; older codes are refused
	RecoveryLeft int       // unused recovery codes
}

// On reports whether 2-step verification is turned on.
func (t TwoStep) On() bool { return !t.ConfirmedAt.IsZero() }

// LoginState is one sign-in attempt in flight, used once.
type LoginState struct {
	State      string
	Provider   string
	Nonce      string
	Verifier   string // PKCE code verifier
	ReturnTo   string
	LinkUserID int64 // non-zero: link the identity to this user instead of signing in
	CreatedAt  time.Time
}

// Project is a catalogue entry.
type Project struct {
	ID          string
	Kind        Kind
	Name        string
	Author      string // credited maker (a team or a person), shown in place of the owner accounts; may be empty
	Summary     string
	Description string
	License     string // SPDX
	SourceURL   string
	IssuesURL   string
	DiscordURL  string
	Repo        string // linked GitHub repository (https://github.com/owner/name), decision 13; empty if none
	ForgeRepo   string // the project's repository on DRED's forge (org/name), spec 7.1; empty if none
	Icon        string // SHA-256 of its picture, a square PNG in the blob store; empty if none (spec 3.2)
	Discovery   bool   // listed for discovery only (spec 1.4.1): not built, hosted or installed by DRED
	ExternalURL string // a discovery listing's link to its author's page
	Categories  []string
	State       ProjectState
	Owners      []User
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Downloads   int64 // all releases, all days

	ArchiveReason string // public explanation for an archived addon
}

// ArchivedAddon keeps the addon archive policy separate from native mod withdrawals.
func (p Project) ArchivedAddon() bool {
	return p.Kind == KindAddon && p.State == StateArchived
}

// ReleaseFile is a file a native mod installs, by its name in the client folder.
type ReleaseFile struct {
	Name   string
	SHA256 string
	Size   int64
}

// NativeFile maps a path in a native mod's built tree to its name in the client folder.
type NativeFile struct{ From, To string }

// NativeBuild is how DRED builds a native mod (spec 1.4), set by a moderator.
type NativeBuild struct {
	ProjectID   string
	Recipe      string
	ClientBuild int
	Files       []NativeFile
	UpdatedBy   int64
	UpdatedAt   time.Time
}

// Dependency is one entry of a release's dependency list (from dred.json).
type Dependency struct {
	ProjectID string  `json:"id"`
	Version   string  `json:"version"`
	Type      DepType `json:"type"`
}

// Release is one version of a project.
type Release struct {
	Checks          UploadChecks `json:"-"` // evidence recorded at submission, never supplied by the author
	ID              int64
	ProjectID       string
	Version         Version
	Channel         Channel
	APIVersions     []int
	Bezgelor        string // the server versions it needs, if any
	Dependencies    []Dependency
	Changelog       string
	FileSHA256      string
	FileSize        int64
	FileName        string
	State           ReleaseState
	WithdrawnReason string
	MinDred         string        // minimum desktop version for plugins
	ClientBuild     int           // a native mod's target client build (spec 1.4); 0 for other kinds
	Files           []ReleaseFile // every file it installs: a native mod's in the client folder, an addon's under the addons folder
	FolderSHA256    string        // an addon's folder fingerprint (spec 6.1); empty for other kinds or until computed
	KeyID           string        // the key that signed its record (spec 3.5); empty if unsigned
	Signature       []byte        // Ed25519 signature of the release record
	HoldReason      string        // why a person must look at it before it is published (spec 3.4)
	UploadedBy      int64
	UploadAddr      string
	Upstream        *UpstreamPackage
	SourceURL       string // the page it was imported from (a GitHub release), if any
	CreatedAt       time.Time
	PublishedAt     time.Time
	Downloads       int64
}

// UpstreamPackage records the pinned inputs of a reviewed binary import.
// The installed names, sizes and digests are in Release.Files.
type UpstreamPackage struct {
	Repository    string       `json:"repository"`
	ReleaseURL    string       `json:"release_url"`
	Tag           string       `json:"tag"`
	Asset         string       `json:"asset"`
	AssetID       int64        `json:"asset_id"`
	ArchiveSHA256 string       `json:"archive_sha256"`
	Files         []NativeFile `json:"files"`
}

// UploadChecks uses stable, persisted bits. Zero means no evidence was recorded.
type UploadChecks int

const (
	CheckedAddon UploadChecks = 1 << iota
	CheckedNative
	CheckedRecipe
	CheckedLua
	LuaReviewFlag
	ScanClean
	ScanUnavailable
	ScanDisabled
	NoLuaFiles
	CheckedLanguage
	CheckedUpstream
)

func (r Release) LanguagePack() bool { return r.Checks&CheckedLanguage != 0 }

// UpstreamCheck records what the hourly GitHub check saw, even without a runner.
type UpstreamCheck struct {
	Tag, Problem string
	CheckedAt    time.Time
	Fingerprints []UpstreamDLL
}

// UpstreamDLL identifies a hand-installed file. It is never an install source.
type UpstreamDLL struct {
	Version     string `json:"version"`
	ClientBuild int    `json:"client_build"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Archive     string `json:"archive_sha256"`
}

// ProjectHook is a linked project's GitHub webhook: the secret GitHub signs
// deliveries with, and the account its imports are published as.
type ProjectHook struct {
	ProjectID string
	Secret    string
	CreatedBy int64
	CreatedAt time.Time
}

// ProjectToken is an upload token for one project (spec 3.3). The token itself
// is shown once, when it is made; only its hash is kept.
type ProjectToken struct {
	ID         int64
	ProjectID  string
	Name       string // what the author calls it ("CI", "my laptop")
	CreatedBy  int64  // uploads with it are published as this account
	CreatedAt  time.Time
	LastUsedAt time.Time
	RevokedAt  time.Time // zero while it works
}

// Active reports whether the token still works.
func (t ProjectToken) Active() bool { return t.RevokedAt.IsZero() }

// ReportKind is what a report says is wrong.
type ReportKind string

const (
	ReportMalware   ReportKind = "malware"
	ReportStolen    ReportKind = "stolen"    // someone else's work, uncredited or against its licence
	ReportBroken    ReportKind = "broken"    // does not work, or breaks the game
	ReportAbuse     ReportKind = "abuse"     // the listing itself: spam, hate, anything the site will not host
	ReportCopyright ReportKind = "copyright" // a takedown claim, made on the claim form
	ReportOther     ReportKind = "other"
)

func (k ReportKind) Valid() bool {
	switch k {
	case ReportMalware, ReportStolen, ReportBroken, ReportAbuse, ReportCopyright, ReportOther:
		return true
	}
	return false
}

// Report is a visitor's report of a project or release, or a copyright claim.
type Report struct {
	ID         int64
	ProjectID  string
	Version    string // the release it is about, if any
	Kind       ReportKind
	Detail     string
	Claimant   string // copyright claims: who claims, and
	Contact    string // how to reach them; staff only
	ReporterID int64  // 0 when the reporter was not signed in
	CreatedAt  time.Time
	Resolution string // the moderator's note once closed
	ResolvedBy int64
	ResolvedAt time.Time
}

// Open reports whether the report still waits for a moderator.
func (r Report) Open() bool { return r.ResolvedAt.IsZero() }

// Screenshot is one picture on a project's page (spec 3.2), stored re-encoded.
type Screenshot struct {
	ID        int64
	ProjectID string
	SHA256    string // of the re-encoded file, its name in the blob store
	Ext       string // ".png" or ".jpg"
	Width     int
	Height    int
	Caption   string
	CreatedBy int64
	CreatedAt time.Time
}

// BuildState is where a build on the forge's runners stands (spec 7).
type BuildState string

const (
	BuildQueued    BuildState = "queued"    // dispatched, waiting for a runner
	BuildRunning   BuildState = "running"   // the job has fetched the source
	BuildSucceeded BuildState = "succeeded" // the result became a release (published or held)
	BuildFailed    BuildState = "failed"    // see Message
)

// Done reports whether the build has finished, either way.
func (s BuildState) Done() bool { return s == BuildSucceeded || s == BuildFailed }

// Build is one build of a project's signed tag on the forge.
type Build struct {
	ID           int64
	ProjectID    string
	Tag          string
	CommitSHA    string
	Version      string
	ActorID      int64 // the owner who pushed the tag; the release is published as them
	State        BuildState
	Message      string
	RunID        int64  // the forge's Actions run
	SourceSHA256 string // of the source archive the job was given
	LogSHA256    string // the job's log, in the blob store
	ReleaseID    int64
	CreatedAt    time.Time
	FinishedAt   time.Time
}

// ModerationAlerts is one batch for the private staff webhook.
type ModerationAlerts struct {
	Reviews     []Release
	Approvals   []Release
	Failures    []Build
	OldestAlert time.Time
}

// AuditEntry is one line of DRED's own audit log. ActorID 0 is the system.
type AuditEntry struct {
	ID      int64
	At      time.Time
	ActorID int64
	Action  string
	Target  string
	Detail  string
	Addr    string
}

// Sort orders for search.
const (
	SortUpdated   = "updated"
	SortDownloads = "downloads"
	SortName      = "name"
	SortNew       = "new"    // newest project first
	SortAuthor    = "author" // the credited author; projects without one last
	SortRelevance = "relevance"
)

// Sorts are the orders a search can ask for. Relevance is how well the name
// matches the text searched for, then downloads.
var Sorts = []string{SortUpdated, SortDownloads, SortNew, SortName, SortAuthor, SortRelevance}

// CategoryCount is a category and how many public projects are in it.
type CategoryCount struct {
	Name string
	N    int
}

// SearchQuery filters and orders projects. Zero values mean "any".
type SearchQuery struct {
	Text          string
	Kind          Kind
	Category      string
	Channel       Channel // has a published release on this channel
	APIVersion    int     // has a published release declaring this API version
	NativeBuild   int     // also match native mods published for this client build when filtering by API
	OwnerID       int64
	Author        string // the credited author, in any case
	Sort          string
	Limit, Offset int
	IncludeHidden bool // staff views: drafts and hidden projects too, and discovery listings
	// IncludeDiscovery shows discovery-only listings, which are left out unless
	// asked for (spec 1.4.1). Asking for the native kind asks for them too.
	IncludeDiscovery bool

	ExcludeClientData     bool // older app versions cannot manage Client Data
	ExcludeArchivedAddons bool // omit from installable results and home page shelves
}

// Store is DRED's persistence. Implementations must be safe for concurrent use.
type Store interface {
	Component(context.Context, string) (*ComponentRules, error)
	SetComponent(context.Context, string, *ComponentRules) error
	ComponentOffers(context.Context, string, bool) ([]ComponentOffer, error)
	SetComponentOffer(context.Context, string, ComponentOffer) error
	StartSync(ctx context.Context, userID int64, pairing string, expires int64) error
	PairSync(ctx context.Context, pairing, device string, now int64) error
	ForgetSync(ctx context.Context, userID int64) error
	ReadSync(ctx context.Context, device string) (int64, string, error)
	WriteSync(ctx context.Context, device string, revision int64, addons string) error

	Close() error

	// Accounts.
	UserByIdentity(ctx context.Context, provider, subject string) (User, error)
	CreateUserWithIdentity(ctx context.Context, u User, id Identity) (User, error)
	LinkIdentity(ctx context.Context, id Identity) error
	// LinkUnfinishedIdentity moves a freshly authenticated sign-in from an empty
	// signup to an existing account. It returns the retired signup's ID for audit.
	LinkUnfinishedIdentity(ctx context.Context, id Identity) (int64, error)
	// UpdateIdentityEmail records the verified address an identity has now, and
	// reports whether it was another one before.
	UpdateIdentityEmail(ctx context.Context, provider, subject, email string) (bool, error)
	Identities(ctx context.Context, userID int64) ([]Identity, error)
	User(ctx context.Context, id int64) (User, error)
	SetLocalPassword(ctx context.Context, subject, hash string) error
	LocalPassword(ctx context.Context, subject string) (string, error)

	// SetBanned bans an account or lifts the ban. ErrNotFound: no such account.
	SetBanned(ctx context.Context, userID int64, banned bool) error

	// Roles.
	GrantRole(ctx context.Context, userID int64, r Role, by int64) error
	RevokeRole(ctx context.Context, userID int64, r Role) error
	Roles(ctx context.Context, userID int64) ([]Role, error)

	// Sessions and sign-in attempts.
	CreateSession(ctx context.Context, s Session) error
	Session(ctx context.Context, tokenHash string, now time.Time) (Session, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	PutLoginState(ctx context.Context, ls LoginState) error
	TakeLoginState(ctx context.Context, state string, notBefore time.Time) (LoginState, error)

	// 2-step verification.
	// TwoStep returns ErrNotFound when the account has neither turned it on nor begun to.
	TwoStep(ctx context.Context, userID int64) (TwoStep, error)
	// BeginTwoStep keeps secret as the account's enrolment secret unless it
	// already has one, confirmed or not, and returns what is kept.
	BeginTwoStep(ctx context.Context, userID int64, secret string, now time.Time) (TwoStep, error)
	// ConfirmTwoStep turns 2-step verification on with the step of the first code
	// and the hashes of the recovery codes. ErrNotFound: no enrolment in progress.
	ConfirmTwoStep(ctx context.Context, userID, step int64, recoveryHashes []string, now time.Time) error
	// UseTwoStepCode records step as used and reports false if it is not newer than the last one used.
	UseTwoStepCode(ctx context.Context, userID, step int64) (bool, error)
	// UseRecoveryCode spends a recovery code, reporting false if it was not one.
	UseRecoveryCode(ctx context.Context, userID int64, hash string) (bool, error)
	// DeleteTwoStep turns 2-step verification off and drops the recovery codes.
	DeleteTwoStep(ctx context.Context, userID int64) error

	// Catalogue.
	// CreateProject returns ErrConflict for a taken id, ErrNameTaken for a taken name.
	CreateProject(ctx context.Context, p Project, ownerIDs []int64) error
	// UnpublishedCount counts owned projects without a first publication, regardless of visibility.
	UnpublishedCount(ctx context.Context, ownerID int64) (int, error)
	// CreateLimitedDraft checks the owner's limit and inserts in one transaction.
	// Returns ErrDraftLimit if no slots remain.
	CreateLimitedDraft(ctx context.Context, p Project, ownerID int64, limit int) error
	// ProjectAvailable reports whether an id and a name are free, counting every
	// project whatever its state. An empty id or name counts as free.
	ProjectAvailable(ctx context.Context, id, name string) (idFree, nameFree bool, err error)
	Project(ctx context.Context, id string) (Project, error)
	// UpdateProject changes a project's name, credit, texts, links, categories
	// and state; its id, kind, repo, owners and dates are not touched.
	// ErrNotFound: no such project; ErrNameTaken: another project has the name.
	UpdateProject(ctx context.Context, p Project) error
	// SetProjectRepo links a project to a repository ("" unlinks). ErrNotFound: no such project.
	SetProjectRepo(ctx context.Context, id, repo string) error
	// SetProjectIcon gives a project its picture by SHA-256 ("" removes it). ErrNotFound: no such project.
	SetProjectIcon(ctx context.Context, id, sha256 string) error
	// MirrorProject records a project's mirror on the forge (forgeRepo) of its
	// source repository (repo): a discovery listing becomes a project DRED
	// builds, keeping its id (spec 1.4.1). ErrNotFound: no such project.
	MirrorProject(ctx context.Context, id, repo, forgeRepo string) error
	LinkedProjects(ctx context.Context) ([]string, error)
	Upstream(ctx context.Context, p Project) (UpstreamCheck, error)
	SaveUpstream(ctx context.Context, p Project, check UpstreamCheck) error
	// SetProjectHook creates or replaces a project's webhook.
	SetProjectHook(ctx context.Context, h ProjectHook) error
	// ProjectHook returns ErrNotFound when the project has none.
	ProjectHook(ctx context.Context, projectID string) (ProjectHook, error)
	DeleteProjectHook(ctx context.Context, projectID string) error
	SearchProjects(ctx context.Context, q SearchQuery) ([]Project, int, error)
	CreateRelease(ctx context.Context, r Release) (Release, error)
	// EverPublished includes withdrawals after publication but excludes rejected submissions.
	EverPublished(ctx context.Context, projectID string) (bool, error)
	Releases(ctx context.Context, projectID string, publishedOnly bool) ([]Release, error)
	// LatestVersions gives each project's highest published version by channel. A
	// project with nothing published is left out.
	LatestVersions(ctx context.Context, projectIDs []string) (map[string]map[Channel]Version, error)
	Release(ctx context.Context, projectID string, v Version) (Release, error)
	Dependents(ctx context.Context, projectID string) ([]string, error)
	// DependentReleases lists the published releases of other projects that
	// depend (required or optional) on exactly that version of a project.
	DependentReleases(ctx context.Context, projectID string, v Version) ([]Release, error)
	// DeleteRelease marks a release deleted with a reason, whatever its state.
	// ErrNotFound: no such release, or it is deleted already.
	DeleteRelease(ctx context.Context, id int64, reason string) error
	// FileInUse reports whether a release that is not deleted has this file.
	FileInUse(ctx context.Context, sha256 string) (bool, error)
	// FileDeleted reports whether a deleted release had this file: it is not taken again.
	FileDeleted(ctx context.Context, sha256 string) (bool, error)
	CountDownload(ctx context.Context, releaseID int64, day time.Time) error

	// Moderation (spec 3.4, 3.7).
	PendingReviews(ctx context.Context) (int, error)
	// ModerationAlerts returns undelivered holds, approvals, failures and expired jobs.
	ModerationAlerts(ctx context.Context, expiredBefore time.Time) (ModerationAlerts, error)
	MarkReviewAlert(ctx context.Context, id int64, at time.Time) error
	MarkApprovalAlert(ctx context.Context, id int64) error
	MarkBuildAlert(ctx context.Context, b Build, at time.Time) error
	MarkReviewReminder(ctx context.Context, at time.Time) error
	// ReleasesInState lists releases in a state, oldest first, with the total.
	ReleasesInState(ctx context.Context, state ReleaseState, limit, offset int) ([]Release, int, error)
	// ApproveRelease publishes a held release at the given time with its signed
	// record (keyID and sig empty when DRED has no signer), and stamps the
	// project's updated time. ErrNotFound when it is not held.
	ApproveRelease(ctx context.Context, id int64, at time.Time, keyID string, sig []byte) error
	// SetSignature replaces the signed record of a published release whose file is
	// still sha256. ErrNotFound when there is no such published release.
	SetSignature(ctx context.Context, releaseID int64, sha256, keyID string, sig []byte) error
	// NativeBuild is a native project's build settings; ErrNotFound if none.
	NativeBuild(ctx context.Context, projectID string) (NativeBuild, error)
	SetNativeBuild(ctx context.Context, nb NativeBuild) error
	// ReleasesByFolder finds the published releases whose folder fingerprint is one of sums.
	ReleasesByFolder(ctx context.Context, sums []string) ([]Release, error)
	// Unfingerprinted lists addon releases (not deleted) without a folder fingerprint, oldest first.
	Unfingerprinted(ctx context.Context, limit int) ([]Release, error)
	// SetFingerprint records a release's file list and folder fingerprint, once.
	SetFingerprint(ctx context.Context, releaseID int64, folderSHA256 string, files []ReleaseFile) error
	// FinishCheck ends a release's wait in the scan queue: to published (signed
	// as given) or to held, whose reason the release already carries.
	// ErrNotFound when the release is not checking.
	FinishCheck(ctx context.Context, id int64, to ReleaseState, holdReason string, checks UploadChecks, at time.Time, keyID string, sig []byte) error
	// SetReleaseState moves a release from one state to another other than
	// published (see ApproveRelease): ErrNotFound when it is not in from; a
	// withdrawal keeps reason.
	SetReleaseState(ctx context.Context, id int64, from, to ReleaseState, reason string, at time.Time) error
	// PublishedBy counts the published releases an account uploaded.
	PublishedBy(ctx context.Context, userID int64) (int, error)
	// UploadAddrSeen reports whether a retained upload address matches addr.
	UploadAddrSeen(ctx context.Context, userID int64, addr string) (bool, error)
	// AcceptTerms records that an account accepted the upload terms of a version.
	AcceptTerms(ctx context.Context, userID int64, version string, at time.Time) error
	// TermsAccepted returns the version of the terms the account accepted, "" if none.
	TermsAccepted(ctx context.Context, userID int64) (string, error)

	// Reports (spec 3.7) and moderation of a project's visibility.
	CreateReport(ctx context.Context, r Report) (Report, error)
	// OpenReports lists the reports waiting for a moderator, oldest first, with the total.
	OpenReports(ctx context.Context, limit, offset int) ([]Report, int, error)
	// ResolveReport closes an open report with a note. ErrNotFound: no such open report.
	ResolveReport(ctx context.Context, id, by int64, resolution string, at time.Time) error
	// DisplayNameTaken uses the same case comparison as SetDisplayName.
	DisplayNameTaken(ctx context.Context, name string) (bool, error)
	// SetDisplayName gives an account made without a name its public one, once.
	// ErrNameTaken: another account has it, in any case. ErrConflict: this
	// account has a name already. ErrNotFound: no such account.
	SetDisplayName(ctx context.Context, userID int64, name string) error
	// SetHandle gives an account its forge handle, once. ErrNameTaken: another
	// account has it. ErrConflict: this account has one already. ErrNotFound: no such account.
	SetHandle(ctx context.Context, userID int64, handle string) error
	// UserByHandle finds the account with that handle. ErrNotFound: none.
	UserByHandle(ctx context.Context, handle string) (User, error)
	// SetProjectState changes a project's visibility. ErrNotFound: no such project.
	SetProjectState(ctx context.Context, id string, state ProjectState) error

	// AddProjectOwner makes an account an owner (a no-op if it is). ErrNotFound: no such project or account.
	AddProjectOwner(ctx context.Context, projectID string, userID int64) error
	// RemoveProjectOwner removes an owner and refuses to remove the last: ErrConflict.
	RemoveProjectOwner(ctx context.Context, projectID string, userID int64) error

	// Upload tokens.
	CreateProjectToken(ctx context.Context, t ProjectToken, hash string) (ProjectToken, error)
	// ProjectTokens lists a project's tokens, newest first, revoked ones too.
	ProjectTokens(ctx context.Context, projectID string) ([]ProjectToken, error)
	// RevokeProjectToken stops a token working. ErrNotFound: no such active token on the project.
	RevokeProjectToken(ctx context.Context, projectID string, id int64, at time.Time) error
	// ProjectTokenByHash finds an active token and stamps its last use. ErrNotFound: unknown or revoked.
	ProjectTokenByHash(ctx context.Context, hash string, at time.Time) (ProjectToken, error)

	// Categories lists the categories of public projects, discovery listings left out, most used first.
	Categories(ctx context.Context) ([]CategoryCount, error)

	// Screenshots (spec 3.2), oldest first.
	AddScreenshot(ctx context.Context, sc Screenshot) (Screenshot, error)
	Screenshots(ctx context.Context, projectID string) ([]Screenshot, error)
	// DeleteScreenshot removes one of a project's screenshots. ErrNotFound: no such screenshot on the project.
	DeleteScreenshot(ctx context.Context, projectID string, id int64) error

	// Builds (spec 7). CreateBuild: ErrConflict when the project has a build of that tag.
	CreateBuild(ctx context.Context, b Build, tokenHash string) (Build, error)
	// RestartBuild queues the build of b's tag anew, with a new token, when it
	// has not succeeded. ErrConflict: it has.
	RestartBuild(ctx context.Context, b Build, tokenHash string) (Build, error)
	Build(ctx context.Context, id int64) (Build, error)
	// SwapBuildCredential changes one queued attempt's credential atomically.
	// ErrNotFound if already claimed, expired, finished or superseded.
	SwapBuildCredential(ctx context.Context, id int64, old, next string, notBefore time.Time) error
	// BuildByToken finds a build by its job token's hash. ErrNotFound: none.
	BuildByToken(ctx context.Context, tokenHash string) (Build, error)
	// UpdateBuild saves a build's progress; only a build that is not done
	// changes. ErrNotFound: no such build, or it is done.
	UpdateBuild(ctx context.Context, b Build) error
	// BuildByRelease finds the build that made a release. ErrNotFound: it was not built on the forge.
	BuildByRelease(ctx context.Context, releaseID int64) (Build, error)
	// Builds lists a project's builds, newest first.
	Builds(ctx context.Context, projectID string, limit int) ([]Build, error)

	// ExpireAddresses clears audit and upload addresses after 90 days.
	ExpireAddresses(ctx context.Context, now time.Time) error

	// Audit log.
	Audit(ctx context.Context, e AuditEntry) error
	AuditLog(ctx context.Context, limit, offset int) ([]AuditEntry, error)
}
