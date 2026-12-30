// Package coding provides opt-in, workspace-relative tools for coding agents.
package coding

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/herlanai/omnix/pkg/fs"
)

const maxFileBytes = 1 << 20

// Workspace scopes file access and read-before-edit observations to one agent.
// Open separate workspaces for independent agents, even in the same directory.
type Workspace struct {
	root     *os.Root
	mu       sync.RWMutex
	observed *fs.ObservationPolicy
	// revision advances on every successful publication, including a
	// partially published batch. It does not track external writers.
	revision uint64
	written  map[string]struct{}
}

// Open anchors all tool operations to an existing directory. Choose a directory
// whose contents may be sent to the model, including any hidden files.
func Open(dir string) (*Workspace, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Workspace{root: root, observed: fs.NewObservationPolicy()}, nil
}

// Close releases the directory handle after the agent has stopped.
func (w *Workspace) Close() error { return w.root.Close() }

func fileError(code fs.FsErrorCode, format string, args ...any) error {
	return &fs.FsError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func diskError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fileError(fs.FSErrNotFound, "%v", err)
	case errors.Is(err, os.ErrPermission):
		return fileError(fs.FSErrPermission, "%v", err)
	default:
		return fileError(fs.FSErrIO, "%v", err)
	}
}

// Reject aliases so a read and an edit refer to the same relative name.
// os.Root provides confinement even if a link is swapped after these checks.
func (w *Workspace) checkPath(name string) error {
	if len(name) > 4096 || !iofs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\x00\r\n") {
		return fileError(fs.FSErrSandboxDenied, "use a workspace-relative path with / separators and no . or .. components")
	}
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' {
			continue
		}
		info, err := w.root.Lstat(name[:i])
		if i == len(name) && errors.Is(err, os.ErrNotExist) {
			return nil // write_file can create this leaf.
		}
		if err != nil {
			return diskError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fileError(fs.FSErrSandboxDenied, "symlinks are not supported: %q", name[:i])
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fileError(fs.FSErrNotRegularFile, "%q is not a regular file", name[:i])
		}
	}
	return nil
}

func validText(text string) error {
	if len(text) > maxFileBytes {
		return fileError(fs.FSErrTooLarge, "file exceeds %d bytes", maxFileBytes)
	}
	if strings.IndexByte(text, 0) >= 0 || !utf8.ValidString(text) {
		return fileError(fs.FSErrNotText, "expected UTF-8 text without NUL bytes")
	}
	return nil
}

// readBounded is shared with search so it can account for binary input too.
// Only read_file records an observation.
func (w *Workspace) readBounded(ctx context.Context, name string) (string, os.FileMode, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if err := w.checkPath(name); err != nil {
		return "", 0, err
	}
	// A FIFO swapped in between Lstat and Open must not block a tool worker.
	f, err := w.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, diskError(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, diskError(err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fileError(fs.FSErrNotRegularFile, "%q is not a regular file", name)
	}
	if info.Size() > maxFileBytes {
		return "", 0, fileError(fs.FSErrTooLarge, "%q exceeds %d bytes", name, maxFileBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return "", 0, diskError(err)
	}
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if len(raw) > maxFileBytes {
		return "", 0, fileError(fs.FSErrTooLarge, "%q exceeds %d bytes", name, maxFileBytes)
	}
	return string(raw), info.Mode().Perm(), nil
}

func (w *Workspace) readText(ctx context.Context, name string) (string, os.FileMode, error) {
	content, mode, err := w.readBounded(ctx, name)
	if err != nil {
		return "", 0, err
	}
	if err := validText(content); err != nil {
		return "", 0, err
	}
	return content, mode, nil
}

func version(content string) fs.FsVersion {
	return fs.FsVersion(fmt.Sprintf("%x", sha256.Sum256([]byte(content))))
}

func (w *Workspace) observe(name, content string) {
	w.observed.Record("", fs.FsTargetKey(name), fs.FsObservation{Kind: "present", Version: version(content)})
}

func stale(name string) error {
	return fileError(fs.FSErrStaleVersion, "%q changed. Use read_file again before editing", name)
}

// publish stages a complete sibling before exposing it. A link cannot replace an
// existing name. Edits recheck the snapshot just before rename. This is a stale
// read guard, not a filesystem transaction against unrelated external writers.
func (w *Workspace) publish(ctx context.Context, name, content string, mode os.FileMode, expected *fs.FsVersion) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validText(content); err != nil {
		return err
	}
	if err := w.checkPath(name); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(name), ".omnix-"+rand.Text())
	f, err := w.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return diskError(err)
	}
	defer w.root.Remove(tmp)
	_, err = f.WriteString(content)
	if err == nil && expected != nil {
		// Restore bits masked by umask.
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return diskError(err)
	}
	if expected != nil {
		current, perm, err := w.readText(ctx, name)
		if err != nil {
			return err
		}
		if version(current) != *expected || perm != mode {
			return stale(name)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if expected == nil {
		err = w.root.Link(tmp, name)
		if errors.Is(err, os.ErrExist) {
			return fileError(fs.FSErrNotObserved, "%q already exists. Use read_file then edit_file", name)
		}
	} else {
		err = w.root.Rename(tmp, name)
	}
	if err != nil {
		return diskError(err)
	}
	w.revision++
	if w.written != nil {
		w.written[name] = struct{}{}
	}
	return nil
}
