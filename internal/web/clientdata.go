package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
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

// Build 16042 has gaps between its template IDs. The desktop also checks
// the actual source row against the player's verified local table.
func supportedTemplate(id int) bool {
	switch id {
	case 21, 72, 140, 144, 145, 150, 151, 155, 171, 174, 182, 183, 185, 191, 192, 195, 196, 198, 207, 208, 220, 234, 235, 242:
		return true
	}
	return (id >= 125 && id <= 130) || (id >= 136 && id <= 138) || (id >= 238 && id <= 240) || (id >= 263 && id <= 303) || (id >= 316 && id <= 321) || (id >= 338 && id <= 531) || (id >= 533 && id <= 605)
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
		if !supportedTemplate(c.Template) || !slices.Contains([]int{1, 3, 4, 5, 12, 13, 16}, c.Race) || seen[c] {
			return rel, nil, fmt.Errorf("Check change %d. Use a unique combination of a build 16042 template and playable race (1, 3, 4, 5, 12, 13 or 16).", i+1)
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
