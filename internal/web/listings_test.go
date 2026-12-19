package web

import (
	"context"
	"net/http"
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
	l := Listing{ID: "bezgelor-field-kit", Name: "Their Kit", Author: "Someone Else", Description: "Made by Someone Else.", License: "AGPL-3.0-only",
		Categories: []string{"tools"}, Channel: "beta", Changelog: "Marked for API 16."}

	got, err := a.srvr.ImportListing(ctx, owner, l, zip, true)
	if err != nil || !strings.HasPrefix(got, "would add project; release 1.2.0 (API [16], ") {
		t.Fatalf("dry run: %q %v", got, err)
	}
	if resp, _ := anon.get("/p/bezgelor-field-kit"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a dry run listed the project: %d", resp.StatusCode)
	}

	if got, err = a.srvr.ImportListing(ctx, owner, l, zip, false); err != nil || !strings.HasSuffix(got, ", published") {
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
	if got, err = a.srvr.ImportListing(ctx, owner, l, zip, false); err != nil || !strings.HasPrefix(got, "nothing to do") {
		t.Errorf("again: %q %v", got, err)
	}
	if _, err = a.srvr.ImportListing(ctx, catalog.User{ID: owner.ID + 99}, l, fieldKitZip(t, "1.3.0", ""), false); err == nil {
		t.Error("imported into another account's project")
	}
	for name, change := range map[string]func(*Listing){
		"licence": func(l *Listing) { l.License = "do what you like" },
		"channel": func(l *Listing) { l.Channel = "nightly" },
		"forge":   func(l *Listing) { l.Forge = true },
	} {
		bad := l
		bad.ID = "bad-one"
		change(&bad)
		if _, err := a.srvr.ImportListing(ctx, owner, bad, zip, true); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}
