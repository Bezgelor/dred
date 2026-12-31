package web

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"

	"dred/internal/catalog"
)

func dictionary(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := io.WriteString(w, s); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestLanguagePack(t *testing.T) {
	const sample = `{"17":"¡Hola, $(player.name)!","9":"☀"}`
	raw := dictionary(t, sample)
	for _, data := range [][]byte{[]byte(sample), raw} {
		in := publishInput{Data: data, WantVersion: "1.0.0", Channel: catalog.ChannelBeta}
		rel, review, err := packageRecipe(catalog.Project{ID: "example"}, &in)
		if err != nil || !rel.LanguagePack() || rel.MinDred != "0.2.8" || len(review) != 1 {
			t.Fatalf("%+v %v %v", rel, review, err)
		}
		z, err := zip.NewReader(bytes.NewReader(in.Data), int64(len(in.Data)))
		if err != nil || len(z.File) != 1 || z.File[0].Name != "client-data.json" {
			t.Fatal("unexpected package", err)
		}
		f, err := z.File[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Recipe languagePack }
		err = json.NewDecoder(f).Decode(&m)
		f.Close()
		if err != nil || m.Recipe.Format != 3 || m.Recipe.Build != 16042 || m.Recipe.Strings["17"] != "¡Hola, $(player.name)!" {
			t.Fatal("wrong manifest", err)
		}
	}
	for _, bad := range []string{`{}`, `{"1":null}`, `{"1":3}`, `{"1":"a","1":"b"}`, `{"1":"a\u0000b"}`, `{"1":"\ud800"}`, `{"0":"x"}`, `{"01":"a"}`, `{"path":"x"}`, `{"1":"a"}{}`, `{"1":[]}`, "MZ", string(raw[:len(raw)-1]), string(raw) + "x", string(raw) + string(raw)} {
		if _, _, err := parseClientData([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
