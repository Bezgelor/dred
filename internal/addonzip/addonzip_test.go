package addonzip

import (
	"archive/zip"
	"bytes"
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

func TestInspectRefuses(t *testing.T) {
	goodToc := entry{name: "A/toc.xml", body: `<Addon Name="A" Version="1.0.0" APIVersion="16"/>`}
	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"not a zip", []byte("hello"), "not a zip"},
		{"empty zip", makeZip(t), "no files"},
		{"two top folders", makeZip(t, goodToc, entry{name: "B/x.lua"}), "one top folder"},
		{"file at top", makeZip(t, entry{name: "toc.xml", body: "x"}), "one top folder"},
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
		es = append(es, entry{name: "A/f" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + ".lua"})
	}
	if _, err := Inspect(makeZip(t, es...)); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Fatalf("err = %v, want too many entries", err)
	}
}
