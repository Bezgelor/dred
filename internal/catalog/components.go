package catalog

// Component owners define compatibility. Other owners may opt in to a registered
// component but cannot supply URLs, binaries or installation paths.
type ComponentRules struct {
	Windows     bool     `json:"windows"`
	Linux       bool     `json:"linux"`
	Conflicts   []string `json:"conflicts,omitempty"`
	WindowsNote string   `json:"windows_note,omitempty"`
	LinuxNote   string   `json:"linux_note,omitempty"`
}
type ComponentOffer struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Rules       ComponentRules `json:"rules"`
	Windows     bool           `json:"-"`
	Linux       bool           `json:"-"`
	Enabled     bool           `json:"-"`
	Preselected bool           `json:"preselected"`
	Description string         `json:"description"`
}
