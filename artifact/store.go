// Package artifact publishes immutable local files in a host-selected output
// directory. Tools cannot choose paths. Readers verify content before reuse.
package artifact

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/herlanai/omnix"
)

const MaxBytes = 128 << 20

type Store struct{ root *os.Root }

var (
	kindPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	suffixPattern = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	filename      = regexp.MustCompile(`^([a-z][a-z0-9_]{0,31})-([a-f0-9]{24})\.([a-z0-9]{1,8})$`)
	ErrIntegrity  = errors.New("artifact: content does not match its receipt")
)

// Open creates the directory with private permissions if absent. Use a
// different directory for each trust boundary. Close when all tools are idle.
func Open(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("artifact: empty directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root}, nil
}

func (s *Store) Close() error { return s.root.Close() }

func (s *Store) Put(ctx context.Context, kind, ext, mime string, data []byte) (omnix.Artifact, error) {
	return s.Write(ctx, kind, ext, mime, bytes.NewReader(data))
}

func (s *Store) JSON(ctx context.Context, kind string, value any) (omnix.Artifact, error) {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return omnix.Artifact{}, err
	}
	return s.Put(ctx, kind, "json", "application/json", append(b, '\n'))
}

type reader struct {
	ctx context.Context
	src io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	return r.src.Read(p)
}

// Write stages a bounded stream then publishes using a hard link, without
// replacing an existing file. Repeated identical content reuses its receipt.
func (s *Store) Write(ctx context.Context, kind, ext, mime string, src io.Reader) (omnix.Artifact, error) {
	var empty omnix.Artifact
	if !kindPattern.MatchString(kind) || !suffixPattern.MatchString(ext) || mime == "" || src == nil {
		return empty, errors.New("artifact: invalid format")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	tmp := ".stage-" + rand.Text()
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return empty, err
	}
	defer s.root.Remove(tmp)
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(reader{ctx, src}, MaxBytes+1))
	if err == nil && (size == 0 || size > MaxBytes) {
		err = fmt.Errorf("artifact: size must be 1..%d bytes", MaxBytes)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	name := kind + "-" + sum[:24] + "." + ext
	receipt := omnix.Artifact{Kind: kind, Location: name, MediaType: mime, SHA256: sum, Bytes: size}
	if err = s.root.Link(tmp, name); errors.Is(err, fs.ErrExist) {
		err = s.Verify(ctx, receipt)
	}
	if err != nil {
		return empty, err
	}
	return receipt, nil
}

func (s *Store) read(ctx context.Context, name string, limit int64, dst io.Writer) (string, int64, error) {
	m := filename.FindStringSubmatch(name)
	if m == nil {
		return "", 0, errors.New("artifact: invalid file reference")
	}
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return "", 0, errors.New("artifact: invalid file type or size")
	}
	f, err := s.root.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(reader{ctx, f}, limit+1))
	if err != nil {
		return "", 0, err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if n != info.Size() || !strings.HasPrefix(digest, m[2]) {
		return "", 0, ErrIntegrity
	}
	return digest, n, nil
}

func (s *Store) Verify(ctx context.Context, a omnix.Artifact) error {
	digest, n, err := s.read(ctx, a.Location, MaxBytes, io.Discard)
	if err != nil {
		return err
	}
	if digest != a.SHA256 || n != a.Bytes || !strings.HasPrefix(a.Location, a.Kind+"-") {
		return ErrIntegrity
	}
	return nil
}

// Read accepts only a file previously published under the specified kind.
func (s *Store) Read(ctx context.Context, kind, name string, limit int64) ([]byte, error) {
	if !kindPattern.MatchString(kind) || !strings.HasPrefix(name, kind+"-") {
		return nil, errors.New("artifact: unexpected kind")
	}
	if limit < 1 || limit > MaxBytes {
		return nil, errors.New("artifact: invalid read limit")
	}
	var b bytes.Buffer
	if _, _, err := s.read(ctx, name, limit, &b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
