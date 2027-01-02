package web

import (
	"net/http"
	"slices"
	"strings"

	"dred/internal/catalog"
)

type releaseNote struct {
	Product, Version, Date, Heading string
	Changes                         []string
}

// Prepend releases in publication order, newest first, including within a day.
// Desktop notes stay hidden until the corresponding download is offered.
var releaseHistory = []releaseNote{
	{"Website", "0.2.25", "2027-01-02", "DRED for Mac", []string{
		"Get the app now offers DRED 0.2.11 for Macs with Apple silicon and macOS 13 or later. Drag it into Applications and open it. Apple has checked the download, and later versions install from within DRED.",
		"Local Server isn’t available on Mac yet.",
	}},
	{"Website", "0.2.24", "2027-01-01", "Release notes for addons hosted on DRED’s forge", []string{
		"Leave What changed blank and DRED checks the forge release description, the annotated tag message and the matching version in CHANGELOG.md, in that order. DRED checks the uploaded files against the tag before using notes from the forge.",
	}},
	{"Website", "0.2.23", "2027-01-01", "GitHub release notes for native mods", []string{
		"Open a native mod’s version to see what changed and follow a link to the original GitHub release. DRED copies the notes before review when the tag matches the exact commit it built.",
	}},
	{"Desktop", "0.2.11", "2027-01-01", "Follow updates in My Addons", []string{
		"DRED opens on My Addons and checks up to four projects at once. Watch each row as it checks or updates, and see how many finished. Check for updates shows the same progress.",
		"Last checked shows how long ago each check succeeded. Hover for the exact time. If an update fails, you can retry it from the row.",
		"In Browse, sort by clicking Name, Downloads, Updated or Author. Search shows the best matches first, and Back returns to your place in the list.",
	}},
	{"Desktop", "0.2.10", "2027-01-01", "Optional components on Windows and Linux", []string{
		"Review recommended components and their files when installing an addon or native mod. Clear the checkbox to skip a recommendation.",
		"Already installed the mod? Open its page in My Addons to add, disable or remove a component without reinstalling the mod. Shared components get their own updates.",
		"For DLLs packaged from an upstream release, DRED shows who built them and where they came from.",
	}},
	{"Website", "0.2.22", "2027-01-01", "Optional components for addons and native mods", []string{
		"Project owners can recommend shared components in Edit project, choose Windows or Linux, and explain what each component adds. Players see these choices starting with desktop 0.2.10.",
		"Shared components stay out of Browse. When staff import DLLs from an upstream release, reviewers can check the source, checksums and destination of each file before approval.",
	}},
	{"Desktop", "0.2.9", "2027-01-01", "Client Data support for archives with unused blocks", []string{
		"If Expanded Race & Class Choices stopped at “KCAP header”, close WildStar and the launcher, then try installing again. Leave the game files and any DRED backup in place.",
		"DRED verifies unused blocks and leaves them untouched. If a check still fails, Copy diagnostics shows which archive field failed and the values DRED found.",
	}},
	{"Website", "0.2.21", "2026-12-31", "Withdraw icon in Versions", []string{
		"Owners and moderators can select the minus icon beside a published version to open its withdrawal form.",
	}},
	{"Website", "0.2.20", "2026-12-30", "Release notes in publication order", []string{
		"Website and desktop updates now appear newest first, even when several ship on the same day.",
	}},
	{"Desktop", "0.2.8", "2026-12-30", "Language packs for WildStar", []string{
		"Select English as the base language in WildStar build 16042, then close the game and launcher. In Client Data, install one language pack alongside your table patches.",
		"DRED keeps the original English for missing translations and incompatible formatting. My Addons shows how many translations were skipped for formatting.",
		"Disable the language pack in My Addons to return to English while keeping your table patches active.",
	}},
	{"Website", "0.2.19", "2026-12-30", "Language packs in Client Data", []string{
		"Authors can submit a translation dictionary as JSON or a compressed .dat file. DRED labels language packs separately from table patches and holds each release for review.",
		"Language packs use English as the base language. Install the English files for WildStar build 16042 and select English in the game. DRED 0.2.8 or newer applies the translation and keeps missing lines in English.",
	}},
	{"Website", "0.2.18", "2026-12-30", "Release reviews and Lua checks", []string{
		"DRED checks Lua syntax before accepting an addon. Fix the reported file and line, then upload the same version again.",
		"Moderators can preview projects and releases in the queue and see which checks passed. Submitted decisions keep processing when you open another release or leave the page.",
	}},
	{"Desktop", "0.2.7", "2026-12-30", "Client Data checks and optional addon sync", []string{
		"Close WildStar and its launcher, then use Settings → Client folder → Verify installation. After a failed Client Data change, choose Copy diagnostics to share the checks without PowerShell. DRED leaves out personal paths and sends nothing automatically.",
		"Pair computers in Settings to sync DRED-managed addons through your account. Sync is off by default. Hand-installed addons, game settings, mods and plugins stay local.",
		"Project overviews display Markdown. Scrolling featured addons in Discover keeps the other lists steady.",
		"Fixed a Linux issue that could report a Client Data file as still in use just after DRED finished with it.",
	}},
	{"Website", "0.2.17", "2026-12-30", "Withdraw a release", []string{
		"Project owners can now choose Withdraw under Versions and give a public reason. DRED stops offering that version for downloads and updates. Its release page stays up so players can see why.",
	}},
	{"Website", "0.2.16", "2026-12-30", "Account pairing for addon sync", []string{
		"Get a one-time code in Account to connect a computer running a version of DRED with Addon sync. You can also disconnect every computer and erase the saved list here.",
	}},
	{"Website", "0.2.15", "2026-12-29", "Shorter release notes pages", []string{
		"Browse six releases at a time or choose Show full history to search all releases in the current tab. Shared links still open the right release.",
	}},
	{"Website", "0.2.14", "2026-12-29", "Authenticator setup and review confirmations", []string{
		"Setup keys are easier to read in groups of four. Copy key puts the key on your clipboard without spaces.",
		"Moderators now get a confirmation with a link to the release after approval.",
	}},
	{"Website", "0.2.13", "2026-12-29", "GitHub release checks", []string{
		"The review queue now names missing or private GitHub repositories and explains how to correct an addon's link. Temporary failures still show when DRED will retry.",
	}},
	{"Website", "0.2.12", "2026-12-29", "Native mod ownership", []string{
		"Authors can manage their listing without receiving write access to the source mirror. Administrators can retry failed builds without owning the listing.",
	}},
	{"Website", "0.2.11", "2026-12-29", "Markdown in release changelogs", []string{
		"“What changed” now displays Markdown lists, emphasis, code and web links, including on existing releases.",
		"Releases awaiting approval show when they were submitted. The publication date appears after approval.",
	}},
	{"Desktop", "0.2.6", "2026-12-29", "Clearer project labels and folder setup", []string{
		"Client Data and Native mod badges now share the same orange style and keep their own labels.",
		"Settings explains which features use your WildStar game folder. Activity confirms the folder you chose.",
		"If an addon requires a DRED plugin or a Client Data mod, DRED identifies it correctly and points you to its own page for review.",
	}},
	{"Website", "0.2.10", "2026-12-29", "More room for addon authors", []string{
		"You can own any number of approved projects. Only projects awaiting their first publication count toward the limit of ten.",
		"Administrators can lift or restore the limit on an author’s profile. All releases still go through the usual checks.",
	}},
	{"Desktop", "0.2.5", "2026-12-29", "Client Data on more WildStar installations", []string{
		"DRED now recognises more ways that WildStar build 16042 stores its game data. If Expanded Race & Class Choices failed the file check, close WildStar and its launcher and try installing the mod again.",
		"Leave your game files and DRED backups in place. There’s no need to resize or replace the archive.",
	}},
	{"Desktop", "0.2.4", "2026-12-28", "Client Data and server plugins", []string{
		"Open Browse and set Show to Client Data to find mods for WildStar build 16042. Close WildStar and its launcher before installing. Changes affect every launch from that game folder.",
		"DRED backs up the original data and checks for conflicts. Use My Addons → Client Data to update, disable or remove a mod. You can restore the original files offline.",
		"New server plugins that use the existing controls can now ship without a DRED update. Your existing server installations and worlds stay in place.",
	}},
	{"Website", "0.2.9", "2026-12-28", "Client Data in the catalogue", []string{
		"Choose Client Data in Browse to find mods that change WildStar game tables. Each listing shows the required game build and DRED version.",
		"Authors can use dred-tbl to compare an original table with an edited copy. Choose New Project → Client Data and upload the JSON patch. Keep the game files on your computer. Staff review each release before publication.",
	}},
	{"Desktop", "0.2.3", "2026-12-27", "NexusForever Server and sidebar tabs", []string{
		"Install the optional NexusForever Server beta from Browse. Start a private world, launch WildStar and back up or restore your characters. Your Bezgelor world stays separate.",
		"The selected sidebar tab now joins the panel it opens.",
	}},
	{"Website", "0.2.8", "2026-12-27", "NexusForever Server", []string{
		"DRED now serves signed NexusForever Server packages for Windows and Linux. Each server project has its own download and signing key.",
	}},
	{"Website", "0.2.7", "2026-12-27", "Project images and visibility", []string{
		"Choose a project picture or screenshot to preview and save it immediately. The editor shows the result and keeps your unsaved project details.",
		"Owners can make an approved addon public directly from its draft page.",
	}},
	{"Website", "0.2.6", "2026-12-27", "Review queue", []string{"Fixed an error that sent Approve and Reject to the wrong address. Reload the queue to retry any reviews that are still waiting."}},
	{"Website", "0.2.5", "2026-12-27", "Publishing and project overviews", []string{
		"Upload a zip with an alpha or beta suffix in toc.xml and confirm the detected channel before publishing.",
		"Project overviews now display Markdown headings, lists, emphasis and web links.",
		"Moderators can review several releases at once and see the result beside each one.",
		"Saving a draft form opened before approval keeps the newly approved project listed.",
	}},
	{"Website", "0.2.4", "2026-12-27", "Share a release", []string{"Use the link icon beside a version to share a project release or an entry in the DRED release notes."}},
	{"Website", "0.2.3", "2026-12-27", "Find your drafts", []string{"Resume a draft from Account or New project. If you enter the name or ID of your own draft, you’ll get a link back to it."}},
	{"Desktop", "0.2.2", "2026-12-27", "Downloads on slow connections", []string{
		"Large downloads keep going on slow connections. If the connection drops, DRED retries automatically and resumes where the server allows it.",
		"If retries fail, DRED shows how far the download got and points you to Activity → Export log.",
	}},
	{"Website", "0.2.2", "2026-12-27", "Setting up two-step verification", []string{"The setup page explains where to enter your key in an authenticator app and why DRED asks for a separate code after single sign-on."}},
	{"Desktop", "0.2.1", "2026-12-26", "Screens that update with your plugins", []string{"Plugins can now bring their own tabs, controls and help text. DRED checks the requested permissions before enabling them.", "Update DRED before installing the Bezgelor Server beta. Search for Bezgelor Server in Browse and choose Install beta."}},
	{"Website", "0.2.1", "2026-12-26", "Plugin listings", []string{"Plugin authors can supply screens with each reviewed release. Listings now include the project owner, source and licence."}},
	{"Desktop", "0.2.0", "2026-12-26", "DRED Plugins and the Bezgelor Server beta", []string{
		"Find DRED Plugins in Browse. Review permissions before installing. Disable or remove a plugin from Settings.",
		"The optional Bezgelor Server beta manages a private Bezgelor world on this computer. The server download is separate and needs WildStar build 16042.",
		"Open Developer to create a separate test world, save snapshots and check local services. Opening the tab starts nothing.",
		"Open full-size screenshots in Gallery. Use the arrow keys to browse, then press Escape or click × to close.",
	}},
	{"Website", "0.2.0", "2026-12-26", "DRED Plugins in Browse", []string{
		"Find optional plugins alongside addons and native client mods. Each plugin lists the DRED version it needs.",
		"Open a screenshot without leaving the project page. Use the arrow keys to browse, then press Escape or click × to close.",
	}},
	{"Desktop", "0.1.2", "2026-12-26", "Install WSMod when WildStar is in Program Files", []string{
		"Windows can ask for approval when you install, update or remove a native mod. Run DRED normally.",
		"Setup and Settings warn you when Windows protects the game folder. Start updates that need approval from My Addons. Background checks leave them pending and record the reason in Activity.",
		"Choose Allow file creation to let WSMod save settings in its own folder. You can also do this later in Settings.",
	}},
	{"Website", "0.1.2", "2026-12-26", "Custom sounds for addons", []string{
		"Addon authors can include mono or stereo PCM WAV alerts. DRED checks the audio format and file length on upload. Existing desktop installations can use these addons.",
	}},
	{"Website", "0.1.1", "2026-12-25", "Archive an addon", []string{
		"Use Edit to archive an addon and explain why. Its page and version history stay visible. DRED stops offering downloads and updates and makes hosted source read-only.",
		"Restore the addon from the same page to offer its published versions again. Withdrawn versions stay withdrawn.",
	}},
	{"Website", "0.1.0", "2026-12-23", "A home for release notes", []string{
		"Check the footer for the website version and follow Release notes to see what changed on the site and in the app.",
		"Project tabs now sit directly below the summary, even when a project has several author tools.",
		"Only native client mods show the native code warning on version pages.",
		"Authors can set up HTTPS pushes with browser sign-in from Connect Git on their project page.",
	}},
	{"Desktop", "0.1.1", "2026-12-22", "Clearer errors and an Activity export", []string{
		"When an action fails, DRED explains what happened in a dialog. Background failures go to Activity.",
		"Export the last 24 hours of Activity to share with support.",
		"DRED can check GitHub for signed app updates using Praeco.",
	}},
	{"Desktop", "0.1.0", "2026-12-20", "DRED for Windows and Linux", []string{
		"Find, install and update WildStar addons. Roll back an update or back up a manual installation before letting DRED manage it.",
		"The setup wizard helps you choose folders and schedule update checks. Native mods appear alongside addons and ask for permission before installation.",
	}},
}

func websiteVersion() string {
	for _, n := range releaseHistory {
		if n.Product == "Website" {
			return n.Version
		}
	}
	return ""
}

func (n releaseNote) Anchor() string {
	if n.Product == "Website" {
		return "website-" + n.Version
	}
	return "desktop-" + n.Version
}

func (s *Server) releaseNotes(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("product")
	if filter != "website" && filter != "desktop" {
		filter = ""
	}
	version, files := s.appDownloads()
	current, err := catalog.ParseVersion(version)
	showDesktop := err == nil && len(files) > 0
	var notes []releaseNote
	for _, n := range releaseHistory {
		if filter != "" && !strings.EqualFold(n.Product, filter) {
			continue
		}
		if n.Product == "Desktop" {
			v, err := catalog.ParseVersion(n.Version)
			if !showDesktop || err != nil || v.Compare(current) > 0 {
				continue
			}
		}
		notes = append(notes, n)
	}
	s.render(w, r, http.StatusOK, "release_notes", "Release notes", struct {
		Filter string
		Pages  [][]releaseNote
	}{filter, slices.Collect(slices.Chunk(notes, 6))})
}
