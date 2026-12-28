package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"dred/internal/catalog"
)

const clientDataMin = "0.2.4"
const recipeLimit = 16 << 10

// An author can copy an existing template and set its race. DRED assigns
// consecutive new IDs. Only the desktop knows how to locate and edit a table.
type templateChange struct {
	Template int `json:"template"`
	Race     int `json:"race"`
}

type clientRecipe struct {
	Format  int              `json:"format"`
	Build   int              `json:"build"`
	Changes []templateChange `json:"changes"`
}

func packageRecipe(p catalog.Project, in *publishInput) (catalog.Release, []string, error) {
	var rel catalog.Release
	v, err := catalog.ParseVersion(in.WantVersion)
	if err != nil || !in.Channel.Valid() {
		return rel, nil, errors.New("Choose a channel and enter a version such as 1.0.0.")
	}
	var recipe clientRecipe
	dec := json.NewDecoder(bytes.NewReader(in.Data))
	dec.DisallowUnknownFields()
	if len(in.Data) > recipeLimit || dec.Decode(&recipe) != nil || dec.Decode(new(any)) != io.EOF || recipe.Format != 1 || recipe.Build != 16042 || len(recipe.Changes) < 1 || len(recipe.Changes) > 64 {
		return rel, nil, errors.New("Choose a format 1 JSON file for build 16042 with 1 to 64 template changes. See the example above.")
	}
	seen := map[templateChange]bool{}
	var review []string
	for i, c := range recipe.Changes {
		if c.Template < 1 || c.Template >= 700 || c.Race < 1 || c.Race > 255 || seen[c] {
			return rel, nil, fmt.Errorf("Check change %d. Use a unique combination of an existing template (1–699) and race (1–255).", i+1)
		}
		seen[c] = true
		review = append(review, fmt.Sprintf("%d from %d with race %d", 700+i, c.Template, c.Race))
	}
	// Rebuild the download from typed data. Never ship the uploaded bytes.
	body := struct {
		Project string       `json:"project"`
		Version string       `json:"version"`
		Recipe  clientRecipe `json:"recipe"`
	}{p.ID, v.String(), recipe}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	entry, err := w.Create("client-data.json")
	if err != nil {
		return rel, nil, err
	}
	if err = json.NewEncoder(entry).Encode(body); err != nil {
		return rel, nil, err
	}
	if err = w.Close(); err != nil {
		return rel, nil, err
	}
	in.Data = buf.Bytes()
	rel = catalog.Release{ProjectID: p.ID, Version: v, Channel: in.Channel, ClientBuild: recipe.Build, MinDred: clientDataMin, FileName: p.ID + "-" + v.String() + ".zip"}
	return rel, []string{"review character creation changes for build 16042 (" + strings.Join(review, ", ") + ")"}, nil
}
