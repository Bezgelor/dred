// Package addonzip reads a WildStar addon zip without extracting it: the one
// top folder, its toc.xml (spec 1.1) and the optional dred.json sidecar. The
// full check pipeline (extension allowlist, antivirus, review flags) is phase
// 1b; this package refuses only what is malformed or unsafe to unpack.
package addonzip

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"dred/internal/catalog"
)

const (
	maxEntries      = 5000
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
	Folder      string
	Version     catalog.Version
	APIVersions []int
	Author      string
	Description string
	DRED        *DredJSON // nil when the zip has no dred.json
	Files       int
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
		if m.Folder == "" {
			m.Folder = top
		}
		if top != m.Folder || (rest == "" && !strings.HasSuffix(f.Name, "/")) {
			return Manifest{}, fmt.Errorf("the zip must hold one top folder (found %q and %q)", m.Folder, f.Name)
		}
		expanded += f.UncompressedSize64
		if expanded > maxExpanded {
			return Manifest{}, errors.New("the zip expands to more than 200 MB")
		}
		if !f.FileInfo().IsDir() {
			m.Files++
			files[path.Clean(f.Name)] = f
		}
	}

	if !folderRe.MatchString(m.Folder) {
		return Manifest{}, fmt.Errorf("folder name %q: letters, digits, dot, dash and underscore only", m.Folder)
	}
	tocFile := files[m.Folder+"/toc.xml"]
	if tocFile == nil {
		return Manifest{}, fmt.Errorf("no toc.xml in %s/", m.Folder)
	}
	tocData, err := readSmall(tocFile)
	if err != nil {
		return Manifest{}, fmt.Errorf("toc.xml: %w", err)
	}
	var root tocRoot
	if err := xml.Unmarshal(tocData, &root); err != nil {
		return Manifest{}, fmt.Errorf("toc.xml: %w", err)
	}
	addons := root.Addons
	if root.XMLName.Local == "Addon" {
		addons = append([]tocAddon{root.tocAddon}, addons...)
	}
	if len(addons) == 0 {
		return Manifest{}, errors.New("toc.xml declares no <Addon>")
	}
	seenAPI := map[int]bool{}
	for i, a := range addons {
		if a.Name != m.Folder {
			return Manifest{}, fmt.Errorf("toc.xml Name %q does not match the folder %q", a.Name, m.Folder)
		}
		v, err := catalog.ParseVersion(a.Version)
		if err != nil {
			return Manifest{}, fmt.Errorf("toc.xml: %w", err)
		}
		if i == 0 {
			m.Version, m.Author, m.Description = v, a.Author, a.Description
		} else if v != m.Version {
			return Manifest{}, fmt.Errorf("toc.xml versions disagree: %s and %s", m.Version, v)
		}
		api, err := strconv.Atoi(a.APIVersion)
		if err != nil || api <= 0 {
			return Manifest{}, fmt.Errorf("toc.xml APIVersion %q is not a number", a.APIVersion)
		}
		if !seenAPI[api] {
			seenAPI[api] = true
			m.APIVersions = append(m.APIVersions, api)
		}
	}
	sort.Ints(m.APIVersions)

	if f := files[m.Folder+"/dred.json"]; f != nil {
		b, err := readSmall(f)
		if err != nil {
			return Manifest{}, fmt.Errorf("dred.json: %w", err)
		}
		var d DredJSON
		if err := json.Unmarshal(b, &d); err != nil {
			return Manifest{}, fmt.Errorf("dred.json: %w", err)
		}
		if err := checkDred(&d, m.Version); err != nil {
			return Manifest{}, err
		}
		m.DRED = &d
	}
	return m, nil
}

func checkDred(d *DredJSON, v catalog.Version) error {
	if !catalog.ValidProjectID(d.ID) {
		return fmt.Errorf("dred.json id %q is not a valid project id", d.ID)
	}
	if d.Version != v.String() {
		return fmt.Errorf("dred.json version %q does not match toc.xml Version %s", d.Version, v)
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
