// Package addonzip reads a WildStar addon zip without extracting it: its
// addon folders, their toc.xml (spec 1.1) and the optional dred.json sidecar. It
// refuses what is malformed or unsafe to unpack, files outside the extension
// allowlist and anything that begins like a program (spec 3.4), and lists the
// review flags a moderator should look at. Antivirus is a separate step.
package addonzip

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"dred/internal/catalog"
)

const (
	maxEntries      = 5000
	maxFolders      = 50
	maxExpanded     = 200 << 20 // all files, expanded
	maxManifestSize = 1 << 20
)

// DredJSON is the sidecar manifest (spec 1.1).
type DredJSON struct {
	ID           string               `json:"id"`
	Version      string               `json:"version"`
	Channel      catalog.Channel      `json:"channel"`
	License      string               `json:"license"`
	Dependencies []catalog.Dependency `json:"dependencies"`
	Bezgelor     string               `json:"bezgelor"`
}

// Manifest is what an addon zip declares.
type Manifest struct {
	Changelog   []byte   // optional CHANGELOG.md in the main addon folder
	Folder      string   // the main addon folder, which names the version
	Folders     []string // every addon folder, sorted
	Version     catalog.Version
	Prerelease  catalog.Channel // suffix in toc.xml, only accepted for confirmed web uploads
	APIVersions []int
	Author      string
	Description string
	DRED        *DredJSON // nil when the zip has no dred.json
	Files       int
	Flags       []string // review flags found in its Lua (spec 3.4), sorted; a person looks at a release that has any
}

type tocAddon struct {
	Name        string `xml:"Name,attr"`
	Version     string `xml:"Version,attr"`
	APIVersion  string `xml:"APIVersion,attr"`
	Author      string `xml:"Author,attr"`
	Description string `xml:"Description,attr"`
}

type tocRoot struct {
	XMLName xml.Name
	tocAddon
	Addons []tocAddon `xml:"Addon"`
}

var folderRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// TocName is the folder an addon's toc.xml names, which its zip must hold it
// in: how a build from source (spec 7) knows what to call the folder.
func TocName(toc []byte) (string, error) {
	if len(toc) > maxManifestSize {
		return "", errors.New("toc.xml is too large")
	}
	var root tocRoot
	if err := xml.Unmarshal(toc, &root); err != nil {
		return "", fmt.Errorf("toc.xml: %w", err)
	}
	name := root.Name
	if root.XMLName.Local != "Addon" {
		if len(root.Addons) == 0 {
			return "", errors.New("toc.xml declares no <Addon>")
		}
		name = root.Addons[0].Name
	}
	if !folderRe.MatchString(name) {
		return "", fmt.Errorf("toc.xml Name %q: letters, digits, dot, dash and underscore only", name)
	}
	return name, nil
}

func safeName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:\x00") {
		return false
	}
	for _, el := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
		if el == "" || el == "." || el == ".." {
			return false
		}
	}
	return true
}

// Inspect reads and checks an addon zip held in memory.
func Inspect(data []byte) (Manifest, error) {
	return inspect(data, false)
}

// InspectUpload also recognises a channel suffix. Only the web form can
// confirm it. Automated publishes still require a numeric toc.xml version.
func InspectUpload(data []byte) (Manifest, error) {
	return inspect(data, true)
}

func splitVersion(raw string) (string, catalog.Channel) {
	if i := strings.IndexAny(raw, "_-"); i >= 0 {
		c := catalog.Channel(strings.ToLower(raw[i+1:]))
		if c == catalog.ChannelBeta || c == catalog.ChannelAlpha {
			return raw[:i], c
		}
	}
	return raw, ""
}

// MatchesVersion accepts the numeric version or the matching suffix.
func (m Manifest) MatchesVersion(raw string) bool {
	v, c := splitVersion(raw)
	return v == m.Version.String() && (c == "" || c == m.Prerelease)
}

func inspect(data []byte, allowSuffix bool) (Manifest, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Manifest{}, fmt.Errorf("not a zip file: %w", err)
	}
	if len(zr.File) == 0 {
		return Manifest{}, errors.New("the zip holds no files")
	}
	if len(zr.File) > maxEntries {
		return Manifest{}, fmt.Errorf("the zip holds %d entries, more than %d", len(zr.File), maxEntries)
	}
	var m Manifest
	var expanded uint64
	files := map[string]*zip.File{}
	folders := map[string]string{} // lower case to the name as written
	seen := map[string]bool{}
	for _, f := range zr.File {
		if !safeName(f.Name) {
			return Manifest{}, fmt.Errorf("unsafe path %q", f.Name)
		}
		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 {
			return Manifest{}, fmt.Errorf("%q is a symlink", f.Name)
		}
		if mode&^(fs.ModeDir|fs.ModePerm) != 0 {
			return Manifest{}, fmt.Errorf("%q is not a plain file or folder", f.Name)
		}
		top, rest, _ := strings.Cut(f.Name, "/")
		if rest == "" && !strings.HasSuffix(f.Name, "/") {
			return Manifest{}, fmt.Errorf("%q is not inside an addon folder: the zip holds folders, each with its toc.xml", f.Name)
		}
		// Windows has one folder where the zip may say two.
		low := strings.ToLower(top)
		if was, ok := folders[low]; !ok {
			folders[low] = top
			m.Folders = append(m.Folders, top)
		} else if was != top {
			return Manifest{}, fmt.Errorf("folders %q and %q differ only in case", was, top)
		}
		if p := strings.ToLower(path.Clean(f.Name)); seen[p] {
			return Manifest{}, fmt.Errorf("%q is in the zip twice (ignoring case)", f.Name)
		} else {
			seen[p] = true
		}
		expanded += f.UncompressedSize64
		if expanded > maxExpanded {
			return Manifest{}, errors.New("the zip expands to more than 200 MB")
		}
		if !f.FileInfo().IsDir() {
			if !allowedFile(f.Name) {
				return Manifest{}, fmt.Errorf("%q is not an allowed file type (allowed: %s)", f.Name, allowedList)
			}
			m.Files++
			files[path.Clean(f.Name)] = f
		}
	}
	if len(m.Folders) > maxFolders {
		return Manifest{}, fmt.Errorf("the zip holds %d addon folders, more than %d", len(m.Folders), maxFolders)
	}
	sort.Strings(m.Folders)
	for _, f := range m.Folders {
		if !folderRe.MatchString(f) {
			return Manifest{}, fmt.Errorf("folder name %q: letters, digits, dot, dash and underscore only", f)
		}
	}
	if m.Folder, err = mainFolder(m.Folders, files); err != nil {
		return Manifest{}, err
	}
	main, err := readToc(files, m.Folder)
	if err != nil {
		return Manifest{}, err
	}
	for i, a := range main.addons {
		number := a.Version
		var channel catalog.Channel
		if allowSuffix {
			number, channel = splitVersion(number)
		}
		v, err := catalog.ParseVersion(number)
		if err != nil {
			return Manifest{}, fmt.Errorf("toc.xml: %w", err)
		}
		if i == 0 {
			m.Version, m.Author, m.Description, m.Prerelease = v, a.Author, a.Description, channel
		} else if v != m.Version || channel != m.Prerelease {
			return Manifest{}, fmt.Errorf("toc.xml versions disagree: %s and %s", main.addons[0].Version, a.Version)
		}
	}
	m.APIVersions = main.apis
	for _, f := range m.Folders {
		if f == m.Folder {
			continue
		}
		t, err := readToc(files, f)
		if err != nil {
			return Manifest{}, err
		}
		for _, api := range m.APIVersions {
			if !slices.Contains(t.apis, api) {
				return Manifest{}, fmt.Errorf("%s/toc.xml lacks APIVersion %d, which %s has: the game would leave that folder out", f, api, m.Folder)
			}
		}
	}

	if err := checkContents(files); err != nil {
		return Manifest{}, err
	}
	m.Flags = reviewFlags(files)
	if f := files[m.Folder+"/CHANGELOG.md"]; f != nil {
		if data, err := readSmall(f); err == nil {
			m.Changelog = data
		}
	}

	if f := files[m.Folder+"/dred.json"]; f != nil {
		b, err := readSmall(f)
		if err != nil {
			return Manifest{}, fmt.Errorf("dred.json: %w", err)
		}
		var d DredJSON
		if err := json.Unmarshal(b, &d); err != nil {
			return Manifest{}, fmt.Errorf("dred.json: %w", err)
		}
		if err := checkDred(&d, m); err != nil {
			return Manifest{}, err
		}
		m.DRED = &d
	}
	return m, nil
}

// mainFolder picks the folder that speaks for the release: the only one, else
// the one holding dred.json, else the one whose name begins every other's
// (ForgeUI beside ForgeUI_MiniMap).
func mainFolder(folders []string, files map[string]*zip.File) (string, error) {
	if len(folders) == 1 {
		return folders[0], nil
	}
	main := ""
	for _, f := range folders {
		if files[f+"/dred.json"] == nil {
			continue
		}
		if main != "" {
			return "", fmt.Errorf("dred.json is in both %s and %s: only the main folder has one", main, f)
		}
		main = f
	}
	if main != "" {
		return main, nil
	}
	for _, f := range folders {
		if !slices.ContainsFunc(folders, func(o string) bool { return !strings.HasPrefix(o, f) }) {
			return f, nil
		}
	}
	return "", fmt.Errorf("the zip holds several addon folders (%s): put a dred.json in the main one", strings.Join(folders, ", "))
}

type tocFile struct {
	addons []tocAddon
	apis   []int // sorted, each once
}

// readToc reads a folder's toc.xml, whose every <Addon> must name the folder
// and the client API it is for.
func readToc(files map[string]*zip.File, folder string) (tocFile, error) {
	f := files[folder+"/toc.xml"]
	if f == nil {
		return tocFile{}, fmt.Errorf("no toc.xml in %s/", folder)
	}
	data, err := readSmall(f)
	if err != nil {
		return tocFile{}, fmt.Errorf("%s/toc.xml: %w", folder, err)
	}
	var root tocRoot
	if err := xml.Unmarshal(data, &root); err != nil {
		return tocFile{}, fmt.Errorf("%s/toc.xml: %w", folder, err)
	}
	t := tocFile{addons: root.Addons}
	if root.XMLName.Local == "Addon" {
		t.addons = append([]tocAddon{root.tocAddon}, t.addons...)
	}
	if len(t.addons) == 0 {
		return tocFile{}, fmt.Errorf("%s/toc.xml declares no <Addon>", folder)
	}
	for _, a := range t.addons {
		if a.Name != folder {
			return tocFile{}, fmt.Errorf("toc.xml Name %q does not match the folder %q", a.Name, folder)
		}
		api, err := strconv.Atoi(a.APIVersion)
		if err != nil || api <= 0 {
			return tocFile{}, fmt.Errorf("%s/toc.xml APIVersion %q is not a number", folder, a.APIVersion)
		}
		if !slices.Contains(t.apis, api) {
			t.apis = append(t.apis, api)
		}
	}
	slices.Sort(t.apis)
	return t, nil
}

func checkDred(d *DredJSON, m Manifest) error {
	if !catalog.ValidProjectID(d.ID) {
		return fmt.Errorf("dred.json id %q is not a valid project id", d.ID)
	}
	if !m.MatchesVersion(d.Version) {
		return fmt.Errorf("dred.json version %q does not match toc.xml Version %s", d.Version, m.Version)
	}
	if m.Prerelease != "" && d.Channel != "" && m.Prerelease != d.Channel {
		return fmt.Errorf("dred.json channel %q disagrees with the %s suffix in toc.xml", d.Channel, m.Prerelease)
	}
	if d.Channel != "" && !d.Channel.Valid() {
		return fmt.Errorf("dred.json channel %q: want release, beta or alpha", d.Channel)
	}
	seen := map[string]bool{}
	for _, dep := range d.Dependencies {
		if !catalog.ValidProjectID(dep.ProjectID) || !dep.Type.Valid() {
			return fmt.Errorf("dred.json dependency %+v: bad id or type", dep)
		}
		if _, err := catalog.ParseVersion(dep.Version); err != nil {
			return fmt.Errorf("dred.json dependency %s: %w", dep.ProjectID, err)
		}
		if dep.ProjectID == d.ID {
			return errors.New("dred.json: the addon depends on itself")
		}
		if seen[dep.ProjectID] {
			return fmt.Errorf("dred.json dependency %s listed twice", dep.ProjectID)
		}
		seen[dep.ProjectID] = true
	}
	return nil
}

func readSmall(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > maxManifestSize {
		return nil, errors.New("larger than 1 MB")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxManifestSize+1))
}

// The extension allowlist (spec 3.4). A few plain names with no extension are
// let through because open licences ask for them.
var allowedExt = map[string]bool{".lua": true, ".xml": true, ".tga": true, ".png": true, ".dds": true, ".ttf": true, ".wav": true, ".txt": true, ".md": true, ".json": true}

var plainNames = map[string]bool{"LICENSE": true, "LICENCE": true, "COPYING": true, "README": true, "NOTICE": true, "CHANGELOG": true}

const allowedList = ".lua .xml .tga .png .dds .ttf .wav .txt .md .json, and LICENSE, README, COPYING, NOTICE, CHANGELOG"

func allowedFile(name string) bool {
	base := path.Base(name)
	if ext := strings.ToLower(path.Ext(base)); ext != "" {
		return allowedExt[ext]
	}
	return plainNames[strings.ToUpper(base)]
}

// programMagic are the first bytes of Linux and macOS programs and of shell
// scripts (a Windows program is told by its "MZ" and a non-text byte after it): a file with an allowed name that begins like one is not
// what its name says.
var programMagic = [][]byte{[]byte("\x7fELF"), []byte("\xcf\xfa\xed\xfe"), []byte("\xfe\xed\xfa\xcf"), []byte("\xce\xfa\xed\xfe"),
	[]byte("\xfe\xed\xfa\xce"), []byte("\xca\xfe\xba\xbe"), []byte("#!"), []byte("\x1bLua"), []byte("\x1bLJ")}

func checkContents(files map[string]*zip.File) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rc, err := files[n].Open()
		if err != nil {
			return fmt.Errorf("%q: %w", n, err)
		}
		if strings.EqualFold(path.Ext(n), ".wav") {
			err := checkWAV(rc, files[n].UncompressedSize64)
			rc.Close()
			if err != nil {
				return fmt.Errorf("%q: %w", n, err)
			}
			continue
		}
		head := make([]byte, 4)
		k, _ := io.ReadFull(rc, head)
		rc.Close()
		isProgram := k >= 4 && head[0] == 'M' && head[1] == 'Z' && (head[2] < 0x20 || head[3] < 0x20) && head[2] != '\t' && head[2] != '\n' && head[2] != '\r' // a Windows program, not text that starts with MZ
		for _, magic := range programMagic {
			if bytes.HasPrefix(head[:k], magic) {
				isProgram = true
			}
		}
		if isProgram {
			return fmt.Errorf("%q begins like a program, not like a %s file", n, path.Ext(n))
		}
	}
	return nil
}

// FlagRule is a call a moderator should look at: a Lua file that mentions Match
// raises the flag Name. The names are the game API's libraries; the owner
// accepted this list (spec 3.4).
type FlagRule struct{ Name, Match string }

var ReviewRules = []FlagRule{
	{"marketplace", "MarketplaceLib"},
	{"mail", "MailSystemLib"},
	{"trade", "TradeLib"},
	{"sends chat", "ChatSystemLib.Command"},
}

const (
	maxScanFile  = 4 << 20  // a Lua file larger than this is flagged, not read
	maxScanTotal = 40 << 20 // all Lua read for flags
)

func reviewFlags(files map[string]*zip.File) []string {
	found := map[string]bool{}
	var read int64
	names := make([]string, 0, len(files))
	for n := range files {
		if strings.EqualFold(path.Ext(n), ".lua") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		f := files[n]
		if f.UncompressedSize64 > maxScanFile || read+int64(f.UncompressedSize64) > maxScanTotal {
			found["too large to scan"] = true
			continue
		}
		rc, err := f.Open()
		if err != nil {
			found["unreadable Lua"] = true
			continue
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxScanFile+1))
		rc.Close()
		if err != nil {
			found["unreadable Lua"] = true
			continue
		}
		read += int64(len(b))
		for _, r := range ReviewRules {
			if bytes.Contains(b, []byte(r.Match)) {
				found[r.Name] = true
			}
		}
	}
	out := make([]string, 0, len(found))
	for n := range found {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// FileSum is one file of an addon zip, by its path under the addons folder
// (Folder/sub/name), with its SHA-256 and size.
type FileSum struct {
	Path   string
	SHA256 string
	Size   int64
}

// Fingerprint hashes every file of an addon zip and combines them into the
// folder's fingerprint (spec 6.1), which the app computes the same way over an
// installed folder to recognise an addon put there by hand: the SHA-256 of
// one line per file, "path<TAB>sha256<LF>", sorted by path. Folders are not
// files; paths keep their case.
func Fingerprint(data []byte) ([]FileSum, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", fmt.Errorf("not a zip file: %w", err)
	}
	var out []FileSum
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !safeName(f.Name) {
			return nil, "", fmt.Errorf("unsafe path %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, "", err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(rc, maxExpanded+1))
		rc.Close()
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", f.Name, err)
		}
		out = append(out, FileSum{Path: path.Clean(f.Name), SHA256: hex.EncodeToString(h.Sum(nil)), Size: n})
	}
	return out, FolderSum(out), nil
}

// FolderSum combines file sums into a folder's fingerprint (see Fingerprint).
func FolderSum(files []FileSum) string {
	sorted := append([]FileSum(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, f := range sorted {
		io.WriteString(h, f.Path+"\t"+f.SHA256+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}
