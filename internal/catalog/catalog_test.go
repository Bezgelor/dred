package catalog

import (
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		want    Version
		wantErr bool
	}{
		{in: "1.1.14", want: Version{1, 1, 14}},
		{in: "0.0.0", want: Version{0, 0, 0}},
		{in: "10.20.30", want: Version{10, 20, 30}},
		{in: "", wantErr: true},
		{in: "1.2", wantErr: true},
		{in: "1.2.3.4", wantErr: true},
		{in: "01.2.3", wantErr: true},
		{in: "1.02.3", wantErr: true},
		{in: "1.2.3-beta", wantErr: true},
		{in: "1.2.3+build", wantErr: true},
		{in: "v1.2.3", wantErr: true},
		{in: "1.-2.3", wantErr: true},
		{in: " 1.2.3", wantErr: true},
		{in: "1.2.99999999999", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseVersion(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseVersion(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("ParseVersion(%q) = %v, want %v", tt.in, got, tt.want)
			}
			if !tt.wantErr && got.String() != tt.in {
				t.Fatalf("String() = %q, want %q", got.String(), tt.in)
			}
		})
	}
}

func TestVersionCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.10.0", "1.9.9", 1},
		{"2.0.0", "10.0.0", -1},
	}
	for _, tt := range tests {
		a, _ := ParseVersion(tt.a)
		b, _ := ParseVersion(tt.b)
		if got := a.Compare(b); got != tt.want {
			t.Errorf("%s.Compare(%s) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestValidProjectID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"bezgelor-field-kit", true},
		{"a", true},
		{"gemini-lib2", true},
		{"", false},
		{"-lead", false},
		{"trail-", false},
		{"Upper", false},
		{"under_score", false},
		{"dot.ted", false},
		{"sp ace", false},
		{"double--dash", true},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
	}
	for _, tt := range tests {
		if got := ValidProjectID(tt.id); got != tt.want {
			t.Errorf("ValidProjectID(%q) = %v, want %v", tt.id, got, tt.want)
		}
	}
}

func TestEnums(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"channel release", Channel("release").Valid()},
		{"channel beta", Channel("beta").Valid()},
		{"channel alpha", Channel("alpha").Valid()},
		{"channel nightly", !Channel("nightly").Valid()},
		{"dep required", DepType("required").Valid()},
		{"dep incompatible", DepType("incompatible").Valid()},
		{"dep tool", !DepType("tool").Valid()},
		{"kind addon", Kind("addon").Valid()},
		{"kind module", Kind("module").Valid()},
		{"kind plugin", Kind("plugin").Valid()},
		{"unknown kind", !Kind("other").Valid()},
		{"state listed", ProjectState("listed").Valid()},
		{"state gone", !ProjectState("gone").Valid()},
		{"role admin", Role("dred.admin").Valid()},
		{"role root", !Role("root").Valid()},
	}
	for _, tt := range tests {
		if !tt.ok {
			t.Errorf("%s: unexpected validity", tt.name)
		}
	}
}

func TestIsStaff(t *testing.T) {
	tests := []struct {
		roles []Role
		want  bool
	}{
		{nil, false},
		{[]Role{RolePublish}, false},
		{[]Role{RoleUnlimitedDrafts}, false},
		{[]Role{RoleModerate}, true},
		{[]Role{RolePublish, RoleAdmin}, true},
	}
	for _, tt := range tests {
		if got := IsStaff(tt.roles); got != tt.want {
			t.Errorf("IsStaff(%v) = %v, want %v", tt.roles, got, tt.want)
		}
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct{ name, want string }{
		{"Bezgelor Field Kit", "bezgelor-field-kit"},
		{"  Gemini   Lib 2 ", "gemini-lib-2"},
		{"Café — Déjà Vu!", "caf-d-j-vu"},
		{"___", ""},
		{"Trailing-", "trailing"},
		{strings.Repeat("ab ", 40), strings.TrimSuffix(strings.Repeat("ab-", 21), "-")},
	}
	for _, tt := range tests {
		got := Slugify(tt.name)
		if got != tt.want {
			t.Errorf("Slugify(%q) = %q, want %q", tt.name, got, tt.want)
		}
		if got != "" && !ValidProjectID(got) {
			t.Errorf("Slugify(%q) = %q is not a valid id", tt.name, got)
		}
	}
}

func TestNameKey(t *testing.T) {
	tests := []struct {
		a, b string
		same bool
	}{
		{"Field Kit", "field kit", true},
		{"Field Kit", "  Field \t Kit ", true},
		{"Field Kit", "FieldKit", false},
		{"Field Kit", "Field Kit 2", false},
	}
	for _, tt := range tests {
		if got := NameKey(tt.a) == NameKey(tt.b); got != tt.same {
			t.Errorf("NameKey(%q) == NameKey(%q): %v, want %v", tt.a, tt.b, got, tt.same)
		}
	}
}
