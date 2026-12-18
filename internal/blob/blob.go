// Package blob stores files once, under the SHA-256 of their content
// (spec 3.8): <dir>/<first two hex digits>/<sha256><ext>.
package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// ErrBadName is returned for a hash or extension that is not well formed.
var ErrBadName = errors.New("blob: bad name")

var (
	sumRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	extRe = regexp.MustCompile(`^\.[a-z0-9]{1,8}(\.[a-z0-9]{1,8})?$`)
)

// Store is a content-addressed directory.
type Store struct {
	dir string
}

// New makes the directory if needed.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o750); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(sum, ext string) (string, error) {
	if !sumRe.MatchString(sum) || !extRe.MatchString(ext) {
		return "", ErrBadName
	}
	return filepath.Join(s.dir, sum[:2], sum+ext), nil
}

// Put writes r and returns its SHA-256 (hex) and size. A file already stored
// is kept as it is: content addressing makes the write idempotent.
func (s *Store) Put(r io.Reader, ext string) (sum string, size int64, err error) {
	if !extRe.MatchString(ext) {
		return "", 0, ErrBadName
	}
	tmp, err := os.CreateTemp(filepath.Join(s.dir, "tmp"), "put-*")
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if tmp != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if size, err = io.Copy(io.MultiWriter(tmp, h), r); err != nil {
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	sum = hex.EncodeToString(h.Sum(nil))
	dst, _ := s.path(sum, ext)
	if _, err := os.Stat(dst); err == nil {
		os.Remove(tmp.Name())
		tmp = nil
		return sum, size, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return "", 0, err
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", 0, fmt.Errorf("blob: %w", err)
	}
	tmp = nil
	return sum, size, nil
}

// Remove deletes a stored file; one that is not there is not an error.
func (s *Store) Remove(sum, ext string) error {
	p, err := s.path(sum, ext)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Open opens a stored file.
func (s *Store) Open(sum, ext string) (*os.File, error) {
	p, err := s.path(sum, ext)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}
