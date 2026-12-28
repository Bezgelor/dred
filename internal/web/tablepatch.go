package web

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Version 2 is a data-only transformation of a single local DB table.
// The desktop resolves fields and verifies types against the actual schema.
type tablePatch struct {
	Format  int         `json:"format"`
	Build   int         `json:"build"`
	Table   string      `json:"table"`
	SHA256  string      `json:"sha256,omitempty"`
	Changes []rowChange `json:"changes"`
}
type rowChange struct {
	Operation string         `json:"operation"`
	ID        *uint32        `json:"id"`
	Source    *uint32        `json:"source,omitempty"`
	Set       map[string]any `json:"set,omitempty"`
}

var tableName = regexp.MustCompile(`^[0-9A-Za-z_]{1,96}\.tbl$`)

func validField(v any) bool {
	switch n := v.(type) {
	case bool:
		return true
	case string:
		return len(n) <= 256 && strings.IndexFunc(n, unicode.IsControl) < 0
	case json.Number:
		if _, err := strconv.ParseUint(string(n), 10, 64); err == nil {
			return true
		}
		f, err := n.Float64()
		return err == nil && math.Abs(f) <= math.MaxFloat32
	}
	return false
}
func (c rowChange) valid() bool {
	if c.ID == nil || *c.ID >= 2_000_000 || len(c.Set) > 256 {
		return false
	}
	for k, v := range c.Set {
		if k == "" || strings.EqualFold(k, "id") || len(k) > 128 || strings.IndexFunc(k, unicode.IsControl) >= 0 || !validField(v) {
			return false
		}
	}
	switch c.Operation {
	case "delete":
		return c.Source == nil && len(c.Set) == 0
	case "add", "update":
		return c.Source == nil && len(c.Set) > 0
	case "clone":
		return c.Source != nil && *c.Source < 2_000_000 && *c.Source != *c.ID
	}
	return false
}

func parseTablePatch(data []byte) (tablePatch, string, error) {
	var p tablePatch
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if len(data) > recipeLimit || dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Format != 2 || p.Build != 16042 || !tableName.MatchString(p.Table) || len(p.Changes) < 1 || len(p.Changes) > 64 {
		return p, "", errors.New("Choose a format 2 JSON patch for a build 16042 table with 1 to 64 row changes.")
	}
	if p.SHA256 != "" {
		if b, err := hex.DecodeString(p.SHA256); err != nil || len(b) != 32 {
			return p, "", errors.New("Check the original table’s SHA-256.")
		}
		p.SHA256 = strings.ToLower(p.SHA256)
	}
	seen := map[uint32]bool{}
	var review []string
	for i, c := range p.Changes {
		if !c.valid() || seen[*c.ID] {
			return p, "", fmt.Errorf("Check change %d. Use add, clone, update or delete and change each row only once.", i+1)
		}
		seen[*c.ID] = true
		if strings.EqualFold(p.Table, "CharacterCreation.tbl") {
			race, _ := c.Set["raceId"].(json.Number)
			v, err := strconv.Atoi(string(race))
			if p.Table != "CharacterCreation.tbl" || c.Source == nil || !supportedTemplate(int(*c.Source)) || *c.ID < 700 || *c.ID >= 764 || len(c.Set) != 1 || err != nil || !playableRace(v) {
				return p, "", errors.New("For character creation, clone a stock template into IDs 700 to 763 and set only raceId to a playable race.")
			}
		}
		detail, _ := json.Marshal(c)
		review = append(review, string(detail))
	}
	return p, fmt.Sprintf("review %s for build %d (%s)", p.Table, p.Build, strings.Join(review, ", ")), nil
}
