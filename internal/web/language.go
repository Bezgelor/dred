package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	languageMin   = "0.2.8"
	languageLimit = 16 << 20
	manifestLimit = 48 << 20
)

// Only the dictionary travels. The desktop supplies the resource name, layout
// and original strings from the player's copy of the English build.
type languagePack struct {
	Format  int               `json:"format"`
	Build   int               `json:"build"`
	Strings map[string]string `json:"strings"`
}

func parseClientData(data []byte) (any, string, error) {
	compressed := bytes.HasPrefix(data, []byte{0x1f, 0x8b})
	if compressed {
		src := bytes.NewReader(data)
		z, err := gzip.NewReader(src)
		if err != nil {
			return nil, "", errors.New("Invalid gzip language pack.")
		}
		z.Multistream(false)
		defer z.Close()
		data, err = io.ReadAll(io.LimitReader(z, manifestLimit+1))
		if err != nil || len(data) > manifestLimit || src.Len() != 0 {
			return nil, "", errors.New("Upload one gzip dictionary up to 48 MiB uncompressed, with no trailing data.")
		}
	}
	if !compressed && len(data) <= recipeLimit {
		var header struct{ Format int }
		if json.Unmarshal(data, &header) == nil && header.Format != 0 {
			return parseRecipe(data)
		}
	}
	bad := errors.New("Upload a table patch up to 16 KiB or a language dictionary of numeric IDs and translated text (.json or gzip .dat). Leave out installers and game files.")
	if !utf8.Valid(data) {
		return nil, "", bad
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, "", bad
	}
	pairs := make(map[string]string)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		id, e := strconv.ParseUint(key, 10, 32)
		if err != nil || !ok || e != nil || id == 0 || id > 771979 || strconv.FormatUint(id, 10) != key || len(pairs) >= 539251 {
			return nil, "", bad
		}
		if _, dup := pairs[key]; dup {
			return nil, "", fmt.Errorf("Duplicate language string ID %s.", key)
		}
		token, err = d.Token()
		value, ok := token.(string)
		if err != nil || !ok || len(value) > 64<<10 || strings.ContainsAny(value, "\x00\uFFFD") {
			return nil, "", fmt.Errorf("String %s needs valid text up to 64 KiB without NUL or replacement characters.", key)
		}
		pairs[key] = value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(pairs) == 0 {
		return nil, "", bad
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, "", bad
	}
	return languagePack{3, 16042, pairs}, fmt.Sprintf("review language pack for build 16042 (English text, %d strings)", len(pairs)), nil
}
