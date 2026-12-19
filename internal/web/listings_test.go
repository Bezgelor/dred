package web

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"dred/internal/addonzip"
	"dred/internal/catalog"
)

func TestImportListing(t *testing.T) {
	a := newApp(t, nil)
	staff, anon := a.browser(), a.browser()
	staff.signInStaff()
	ctx := context.Background()
	owner, err := a.store.UserByIdentity(ctx, "stub", "staff-1")
	if err != nil {
		t.Fatal(err)
	}
	zip := fieldKitZip(t, "1.2.0", "")
	files := map[string][]byte{"kit.zip": zip, "icon.png": pngWithText(t, 300, 200, "x"), "shot.png": pngWithText(t, 640, 360, "x"), "tiny.png": pngWithText(t, 20, 20, "x")}
	read := func(name string) ([]byte, error) {
		if b, ok := files[name]; ok {
			return b, nil
		}
		return nil, os.ErrNotExist
	}
	l := Listing{Zip: "kit.zip", ID: "bezgelor-field-kit", Name: "Their Kit", Author: "Someone Else", Description: "Made by Someone Else.", License: "AGPL-3.0-only",
		Categories: []string{"tools"}, Channel: "beta", Changelog: "Marked for API 16."}

	got, err := a.srvr.ImportListing(ctx, owner, l, read, true)
	if err != nil || !strings.HasPrefix(got, "would add project; release 1.2.0 (API [16], ") {
		t.Fatalf("dry run: %q %v", got, err)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a dry run listed the project: %d", resp.StatusCode)
	}

	if got, err = a.srvr.ImportListing(ctx, owner, l, read, false); err != nil || !strings.HasSuffix(got, ", published") {
		t.Fatalf("import: %q %v", got, err)
	}
	v, _ := catalog.ParseVersion("1.2.0")
	rel, err := a.store.Release(ctx, l.ID, v)
	_, sum, _ := addonzip.Fingerprint(zip)
	if err != nil || rel.Channel != catalog.ChannelBeta || rel.Changelog != l.Changelog || rel.FolderSHA256 != sum || rel.UploadedBy != owner.ID {
		t.Errorf("release %+v %v", rel, err)
	}
	if _, body := anon.get("/p/bezgelor-field-kit"); !strings.Contains(body, "Made by Someone Else.") || !strings.Contains(body, "Someone Else") {
		t.Errorf("the page lacks the maker:\n%s", body)
	}

	// Again: nothing changes. Another account's project is not touched.
	if got, err = a.srvr.ImportListing(ctx, owner, l, read, false); err != nil || !strings.HasPrefix(got, "nothing to do") {
		t.Errorf("again: %q %v", got, err)
	}
	if _, err = a.srvr.ImportListing(ctx, catalog.User{ID: owner.ID + 99}, l, read, false); err == nil {
		t.Error("imported into another account's project")
	}
	// Pictures can follow once the project is there, and are added once.
	l.Icon, l.Screenshots = "icon.png", []Shot{{"shot.png", "By its author."}, {"shot.png", ""}}
	if got, err = a.srvr.ImportListing(ctx, owner, l, read, false); err != nil || got != "added picture; 2 screenshots" {
		t.Errorf("pictures: %q %v", got, err)
	}
	p, _ := a.store.Project(ctx, l.ID)
	shots, _ := a.store.Screenshots(ctx, l.ID)
	if p.Icon == "" || len(shots) != 2 || shots[0].Caption != "By its author." || shots[0].Width != 640 {
		t.Errorf("stored pictures: %q %+v", p.Icon, shots)
	}
	if resp, _ := anon.get(iconPath(p)); resp.StatusCode != http.StatusOK {
		t.Errorf("the picture is not served: %d", resp.StatusCode)
	}
	if got, err = a.srvr.ImportListing(ctx, owner, l, read, false); err != nil || !strings.HasPrefix(got, "nothing to do") {
		t.Errorf("pictures again: %q %v", got, err)
	}
	for name, change := range map[string]func(*Listing){
		"licence": func(l *Listing) { l.License = "do what you like" },
		"channel": func(l *Listing) { l.Channel = "nightly" },
		"zip":     func(l *Listing) { l.Zip = "gone.zip" },
		"picture": func(l *Listing) { l.Icon = "tiny.png" },
		"shot":    func(l *Listing) { l.Screenshots = []Shot{{File: "kit.zip"}} },
		"forge":   func(l *Listing) { l.Forge = true },
	} {
		bad := l
		bad.ID = "bad-one"
		change(&bad)
		if _, err := a.srvr.ImportListing(ctx, owner, bad, read, true); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}
