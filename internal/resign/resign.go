// Package resign signs published releases again with the signing service's
// current key: after the key changes, or for releases published before DRED had
// a signer (docs/SIGNING.md).
package resign

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"

	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/signing"
)

// Result is what happened, or would happen, to one release the current key has
// not signed.
type Result struct {
	Release catalog.Release // as it was before
	Err     error           // why it was not signed; nil if it was, or would be
}

// Run goes through every published release whose record does not check against
// the signer's key, and signs it when apply is set. A release is signed only if
// the file DRED holds is the one its record names. One release failing does not
// stop the others; the error returned is for the run as a whole.
func Run(ctx context.Context, st catalog.Store, blobs *blob.Store, sg signing.Signer, apply bool) (good int, out []Result, err error) {
	// Read whole before anything is signed, so that the pages do not shift under it.
	var all []catalog.Release
	for {
		page, total, err := st.ReleasesInState(ctx, catalog.ReleasePublished, 200, len(all))
		if err != nil {
			return 0, nil, err
		}
		all = append(all, page...)
		if len(page) == 0 || len(all) >= total {
			break
		}
	}
	for _, r := range all {
		if err := ctx.Err(); err != nil {
			return good, out, err
		}
		rec := signing.Record{Project: r.ProjectID, Version: r.Version.String(), Channel: string(r.Channel), SHA256: r.FileSHA256, PublishedAt: r.PublishedAt}
		if r.KeyID == sg.KeyID() && signing.Verify(sg.PublicKey(), signing.Signed{Record: rec, KeyID: r.KeyID, Signature: r.Signature}) == nil {
			good++
			continue
		}
		res := Result{Release: r, Err: checkFile(blobs, r.FileSHA256)}
		if res.Err == nil && apply {
			res.Err = signOne(ctx, st, sg, r.ID, rec)
		}
		out = append(out, res)
	}
	return good, out, nil
}

func signOne(ctx context.Context, st catalog.Store, sg signing.Signer, id int64, rec signing.Record) error {
	s, err := sg.Sign(ctx, rec)
	if err != nil {
		return err
	}
	return st.SetSignature(ctx, id, rec.SHA256, s.KeyID, s.Signature)
}

func checkFile(blobs *blob.Store, sum string) error {
	f, err := blobs.Open(sum, ".zip")
	if err != nil {
		return fmt.Errorf("its file cannot be read: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("its file cannot be read: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return fmt.Errorf("its stored file is not the one that was published")
	}
	return nil
}
