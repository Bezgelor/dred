package plugins

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"dred/internal/catalog"
)

var deviceName = regexp.MustCompile("^(con|prn|aux|nul|com[0-9]|lpt[0-9])$")

// Reject unsafe runtime addresses and filenames before signing. The desktop
// also checks the Ed25519 point, grants and typed controls on every load.
func checkRuntime(raw json.RawMessage, project, service string, protocol int, minVersion catalog.Version, permissions []string) error {
	if len(raw) == 0 {
		return nil
	}
	var runtime struct {
		Feed, PublicKey, Executable string
		ClientOnPlay                *bool
	}
	bad := errors.New("invalid plugin runtime declaration")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&runtime); err != nil || protocol != 1 || minVersion.Compare(catalog.Version{Minor: 2, Patch: 4}) < 0 || runtime.ClientOnPlay == nil || len(service) > 128 {
		return bad
	}
	for _, part := range strings.Split(service, ".") {
		if !catalog.ValidProjectID(part) {
			return bad
		}
	}
	feedID := project
	if project == "bezgelor-server" {
		feedID = "bezgelor"
	}
	if project == "bezgelor" || runtime.Feed != "https://dred.bezgelor.com/runtimes/"+feedID || !catalog.ValidProjectID(runtime.Executable) || deviceName.MatchString(runtime.Executable) {
		return bad
	}
	key, err := base64.StdEncoding.Strict().DecodeString(runtime.PublicKey)
	if err != nil || len(key) != 32 || len(runtime.PublicKey) != 44 || bytes.Equal(key, make([]byte, 32)) {
		return bad
	}
	seen := map[string]bool{}
	for _, grant := range permissions {
		switch grant {
		case "runtime.manage", "launcher.local", "client.readSelected", "account.reveal", "world.backup":
			if seen[grant] {
				return bad
			}
			seen[grant] = true
		default:
			return bad
		}
	}
	if !seen["runtime.manage"] {
		return bad
	}
	return nil
}
