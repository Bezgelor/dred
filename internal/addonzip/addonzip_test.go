package addonzip

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
)

type entry struct {
	name, body string
	symlink    bool
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.symlink {
			h.SetMode(0o777 | 1<<27) // os.ModeSymlink
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	zw.Close()
	return buf.Bytes()
}

const toc = `<?xml version="1.0" encoding="UTF-8"?>
<Addon Name="BezgelorFieldKit" Version="1.1.14" APIVersion="16" Author="Bezgelor" Description="Testing.">
    <Script Name="FieldKit.lua"/>
</Addon>`

const dredJSON = `{"id": "bezgelor-field-kit", "version": "1.1.14", "channel": "release", "license": "AGPL-3.0-only",
  "dependencies": [{"id": "gemini-lib", "version": "2.3.0", "type": "required"}], "bezgelor": ">= 1.2.0"}`

func TestInspectGood(t *testing.T) {
	data := makeZip(t,
		entry{name: "BezgelorFieldKit/"},
		entry{name: "BezgelorFieldKit/toc.xml", body: toc},
		entry{name: "BezgelorFieldKit/dred.json", body: dredJSON},
		entry{name: "BezgelorFieldKit/FieldKit.lua", body: "-- lua"},
	)
	m, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if m.Folder != "BezgelorFieldKit" || m.Version.String() != "1.1.14" || len(m.APIVersions) != 1 || m.APIVersions[0] != 16 || m.Author != "Bezgelor" {
		t.Fatalf("manifest %+v", m)
	}
	if m.DRED == nil || m.DRED.ID != "bezgelor-field-kit" || len(m.DRED.Dependencies) != 1 || m.DRED.Bezgelor != ">= 1.2.0" {
		t.Fatalf("dred.json %+v", m.DRED)
	}
	if m.Files != 3 {
		t.Errorf("files %d, want 3", m.Files)
	}
}

func TestInspectWrappedAddons(t *testing.T) {
	// toc.xml may also list several <Addon> elements under another root.
	data := makeZip(t, entry{name: "Multi/toc.xml", body: `<Addons>
		<Addon Name="Multi" Version="2.0.0" APIVersion="15"/><Addon Name="Multi" Version="2.0.0" APIVersion="16"/></Addons>`})
	m, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.APIVersions) != 2 || m.APIVersions[0] != 15 || m.APIVersions[1] != 16 || m.DRED != nil {
		t.Fatalf("manifest %+v", m)
	}
}

func TestInspectSeveralFolders(t *testing.T) {
	// The main folder is the one whose name begins the others'; they keep
	// their own versions, or none.
	ui := []entry{
		{name: "UI_Map/toc.xml", body: `<Addon Name="UI_Map" APIVersion="16"/>`},
		{name: "UI_Map/map.lua", body: "MailSystemLib.x()"},
		{name: "UI/toc.xml", body: `<Addon Name="UI" Version="1.2.0" APIVersion="16" Author="Someone"/>`},
		{name: "UI_Bars/toc.xml", body: `<Addon Name="UI_Bars" Version="0.3" APIVersion="16"/>`},
	}
	m, err := Inspect(makeZip(t, ui...))
	if err != nil {
		t.Fatal(err)
	}
	if m.Folder != "UI" || strings.Join(m.Folders, ",") != "UI,UI_Bars,UI_Map" || m.Version.String() != "1.2.0" || m.Author != "Someone" || m.Files != 4 {
		t.Errorf("manifest %+v", m)
	}
	if strings.Join(m.Flags, ",") != "mail" {
		t.Errorf("flags %v: every folder's Lua is read", m.Flags)
	}
	// dred.json says which is the main one when the names do not.
	m, err = Inspect(makeZip(t,
		entry{name: "Lib/toc.xml", body: `<Addon Name="Lib" Version="9" APIVersion="16"/>`},
		entry{name: "Main/toc.xml", body: `<Addon Name="Main" Version="1.0.0" APIVersion="16"/>`},
		entry{name: "Main/dred.json", body: `{"id":"main","version":"1.0.0"}`}))
	if err != nil || m.Folder != "Main" || m.DRED == nil || m.DRED.ID != "main" {
		t.Errorf("by dred.json: %+v %v", m, err)
	}
}

func TestInspectRefuses(t *testing.T) {
	goodToc := entry{name: "A/toc.xml", body: `<Addon Name="A" Version="1.0.0" APIVersion="16"/>`}
	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"not a zip", []byte("hello"), "not a zip"},
		{"empty zip", makeZip(t), "no files"},
		{"second folder without toc", makeZip(t, goodToc, entry{name: "AB/x.lua"}), "no toc.xml in AB/"},
		{"second folder with another name", makeZip(t, goodToc, entry{name: "AB/toc.xml", body: `<Addon Name="A" APIVersion="16"/>`}), "does not match the folder"},
		{"second folder for another API", makeZip(t, goodToc, entry{name: "AB/toc.xml", body: `<Addon Name="AB" APIVersion="15"/>`}), "lacks APIVersion 16"},
		{"no main folder", makeZip(t, goodToc, entry{name: "B/toc.xml", body: `<Addon Name="B" APIVersion="16"/>`}), "put a dred.json in the main one"},
		{"two dred.json", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{}`}, entry{name: "AB/dred.json", body: `{}`}), "in both A and AB"},
		{"folders differ in case", makeZip(t, goodToc, entry{name: "a/x.lua"}), "differ only in case"},
		{"files differ in case", makeZip(t, goodToc, entry{name: "A/x.lua"}, entry{name: "A/X.lua"}), "twice"},
		{"file at top", makeZip(t, entry{name: "toc.xml", body: "x"}), "not inside an addon folder"},
		{"dot dot", makeZip(t, goodToc, entry{name: "A/../evil.lua"}), "unsafe path"},
		{"absolute", makeZip(t, entry{name: "/A/toc.xml"}), "unsafe path"},
		{"backslash", makeZip(t, goodToc, entry{name: `A\x.lua`}), "unsafe path"},
		{"drive letter", makeZip(t, goodToc, entry{name: "A/C:x.lua"}), "unsafe path"},
		{"symlink", makeZip(t, goodToc, entry{name: "A/link", body: "/etc/passwd", symlink: true}), "symlink"},
		{"odd folder name", makeZip(t, entry{name: `A"B/toc.xml`}), "folder name"},
		{"no toc", makeZip(t, entry{name: "A/x.lua"}), "toc.xml"},
		{"bad xml", makeZip(t, entry{name: "A/toc.xml", body: "<Addon"}), "toc.xml"},
		{"name differs from folder", makeZip(t, entry{name: "A/toc.xml", body: `<Addon Name="B" Version="1.0.0" APIVersion="16"/>`}), "Name"},
		{"loose version", makeZip(t, entry{name: "A/toc.xml", body: `<Addon Name="A" Version="1.0" APIVersion="16"/>`}), "version"},
		{"no api version", makeZip(t, entry{name: "A/toc.xml", body: `<Addon Name="A" Version="1.0.0"/>`}), "APIVersion"},
		{"versions disagree", makeZip(t, entry{name: "A/toc.xml", body: `<R><Addon Name="A" Version="1.0.0" APIVersion="16"/><Addon Name="A" Version="1.0.1" APIVersion="16"/></R>`}), "disagree"},
		{"dred.json version", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"a","version":"1.0.1"}`}), "dred.json version"},
		{"dred.json bad json", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{`}), "dred.json"},
		{"dred.json bad id", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"A A","version":"1.0.0"}`}), "id"},
		{"dred.json bad channel", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"a","version":"1.0.0","channel":"nightly"}`}), "channel"},
		{"dred.json bad dep type", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"a","version":"1.0.0","dependencies":[{"id":"b","version":"1.0.0","type":"tool"}]}`}), "dependency"},
		{"dred.json loose dep version", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"a","version":"1.0.0","dependencies":[{"id":"b","version":">=1","type":"required"}]}`}), "dependency"},
		{"dred.json self dep", makeZip(t, goodToc, entry{name: "A/dred.json", body: `{"id":"a","version":"1.0.0","dependencies":[{"id":"a","version":"1.0.0","type":"required"}]}`}), "itself"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Inspect(tt.data)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestInspectRefusesTooManyEntries(t *testing.T) {
	es := []entry{{name: "A/toc.xml", body: `<Addon Name="A" Version="1.0.0" APIVersion="16"/>`}}
	for i := 0; i <= maxEntries; i++ {
		es = append(es, entry{name: "A/f" + strings.Repeat("x", i%7) + strconv.Itoa(i) + ".lua"})
	}
	if _, err := Inspect(makeZip(t, es...)); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Fatalf("err = %v, want too many entries", err)
	}
}

func TestAllowlistAndPrograms(t *testing.T) {
	good := func(extra ...entry) []byte {
		return makeZip(t, append([]entry{{name: "BezgelorFieldKit/toc.xml", body: toc}, {name: "BezgelorFieldKit/FieldKit.lua", body: "-- lua"}}, extra...)...)
	}
	for _, name := range []string{"Art/icon.tga", "Art/Icon.PNG", "Art/x.dds", "Fonts/f.ttf", "README.md", "notes.txt", "data.json", "Forms.xml", "LICENSE", "COPYING", "readme"} {
		if _, err := Inspect(good(entry{name: "BezgelorFieldKit/" + name, body: "x"})); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for _, name := range []string{"x.exe", "x.dll", "x.so", "x.dylib", "x.beam", "x.sh", "x.bat", "x.ps1", "x.jar", "x.mp3", "x.zip", ".hidden", "Makefile", "x.lua.exe", "x.js"} {
		if _, err := Inspect(good(entry{name: "BezgelorFieldKit/" + name, body: "x"})); err == nil || !strings.Contains(err.Error(), "not an allowed file type") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, body := range map[string]string{
		"bytecode.lua": "\x1bLua", "jit.txt": "\x1bLJ", "a.png": "\x7fELF\x02\x01", "b.tga": "MZ\x90\x00\x03", "c.lua": "#!/bin/sh\nrm -rf", "d.dds": "\xcf\xfa\xed\xfe\x07", "e.txt": "\xca\xfe\xba\xbe",
	} {
		if _, err := Inspect(good(entry{name: "BezgelorFieldKit/" + name, body: body})); err == nil || !strings.Contains(err.Error(), "begins like a program") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Text that happens to start with MZ is text.
	if _, err := Inspect(good(entry{name: "BezgelorFieldKit/README.md", body: "MZ-Healer: heals."})); err != nil {
		t.Errorf("a README starting with MZ: %v", err)
	}
}

func TestReviewFlags(t *testing.T) {
	zipWith := func(lua string) []byte {
		return makeZip(t, entry{name: "BezgelorFieldKit/toc.xml", body: toc}, entry{name: "BezgelorFieldKit/FieldKit.lua", body: lua})
	}
	m, err := Inspect(zipWith("-- harmless\nlocal x = 1"))
	if err != nil || len(m.Flags) != 0 {
		t.Fatalf("clean: %v %v", m.Flags, err)
	}
	m, err = Inspect(zipWith("local m = MarketplaceLib.GetItem()\nChatSystemLib.Command('/say hi')\nMarketplaceLib.Again()"))
	if err != nil || strings.Join(m.Flags, ",") != "marketplace,sends chat" {
		t.Fatalf("flags: %v %v", m.Flags, err)
	}
	// Only Lua is read: the same words in a README raise nothing.
	m, err = Inspect(makeZip(t, entry{name: "BezgelorFieldKit/toc.xml", body: toc}, entry{name: "BezgelorFieldKit/README.md", body: "uses MarketplaceLib"}))
	if err != nil || len(m.Flags) != 0 {
		t.Fatalf("README: %v %v", m.Flags, err)
	}
}

func TestFingerprint(t *testing.T) {
	// A fixed example, so the app's implementation can check itself against it.
	a := makeZip(t, entry{name: "Kit/"}, entry{name: "Kit/toc.xml", body: "toc"}, entry{name: "Kit/sub/a.lua", body: "-- a"})
	files, folder, err := Fingerprint(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "Kit/toc.xml" || files[0].Size != 3 || files[1].Path != "Kit/sub/a.lua" {
		t.Fatalf("files: %+v", files)
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	want := sum("Kit/sub/a.lua\t" + sum("-- a") + "\nKit/toc.xml\t" + sum("toc") + "\n")
	if folder != want || files[0].SHA256 != sum("toc") {
		t.Errorf("folder %s, want %s", folder, want)
	}
	// The order in the zip does not matter; a changed byte does.
	b := makeZip(t, entry{name: "Kit/sub/a.lua", body: "-- a"}, entry{name: "Kit/toc.xml", body: "toc"})
	if _, fb, _ := Fingerprint(b); fb != folder {
		t.Errorf("order changed the fingerprint")
	}
	c := makeZip(t, entry{name: "Kit/sub/a.lua", body: "-- b"}, entry{name: "Kit/toc.xml", body: "toc"})
	if _, fc, _ := Fingerprint(c); fc == folder {
		t.Errorf("a changed file kept the fingerprint")
	}
	if _, _, err := Fingerprint(makeZip(t, entry{name: "../x", body: "x"})); err == nil {
		t.Errorf("an unsafe path was fingerprinted")
	}
}

func TestChannelSuffixIsOnlyForConfirmedUploads(t *testing.T) {
	data := makeZip(t, entry{name: "BezgelorFieldKit/toc.xml", body: strings.Replace(toc, "1.1.14", "1.1.14_bEtA", 1)}, entry{name: "BezgelorFieldKit/dred.json", body: strings.Replace(dredJSON, "release", "beta", 1)})
	if _, err := Inspect(data); err == nil {
		t.Error("unconfirmed import accepted")
	}
	if m, err := InspectUpload(data); err != nil || m.Prerelease != "beta" || m.Version.String() != "1.1.14" {
		t.Fatalf("numeric sidecar: %v %+v", err, m)
	}
	for _, v := range []string{"1.1.14", "1.1.14-alpha"} {
		raw := `<Addons><Addon Name="Kit" Version="1.1.14_beta" APIVersion="15"/><Addon Name="Kit" Version="` + v + `" APIVersion="16"/></Addons>`
		if _, err := InspectUpload(makeZip(t, entry{name: "Kit/toc.xml", body: raw})); err == nil || !strings.Contains(err.Error(), "versions disagree") {
			t.Errorf("inconsistent channels: %v", err)
		}
	}
}
