package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

type createInput struct {
	Path string `json:"path"`
	Text string `json:"text"`
}
type replacement struct {
	Old string `json:"old" doc:"Nonempty text that occurs exactly once, including whitespace."`
	New string `json:"new"`
}
type editInput struct {
	Path   string        `json:"path"`
	SHA256 string        `json:"sha256" doc:"Exact SHA-256 returned by the last read_file."`
	Edits  []replacement `json:"edits" doc:"One to 32 replacements applied in order, all or none."`
}
type change struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Previous string `json:"previous_sha256,omitempty"`
	Bytes    int    `json:"bytes"`
}

var ErrChanged = errors.New("workspace: stale file, read it again before editing")

func (w *Workspace) create(ctx context.Context, q createInput) (change, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.save(ctx, q.Path, q.Text, "", 0600)
}

func (w *Workspace) edit(ctx context.Context, q editInput) (change, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(q.Edits) == 0 || len(q.Edits) > 32 {
		return change{}, errors.New("workspace: expected 1..32 edits")
	}
	text, mode, err := w.text(ctx, q.Path)
	if err != nil {
		return change{}, err
	}
	if digest(text) != q.SHA256 {
		return change{}, ErrChanged
	}
	for _, e := range q.Edits {
		if e.Old == "" {
			return change{}, errors.New("workspace: empty match")
		}
		at := strings.Index(text, e.Old)
		if at < 0 || strings.Index(text[at+1:], e.Old) >= 0 {
			return change{}, errors.New("workspace: old text must match exactly once")
		}
		if len(text)-len(e.Old)+len(e.New) > maxFile {
			return change{}, errors.New("workspace: result exceeds 1 MiB")
		}
		text = text[:at] + e.New + text[at+len(e.Old):]
	}
	return w.save(ctx, q.Path, text, q.SHA256, mode)
}

func (w *Workspace) save(ctx context.Context, name, text, previous string, mode fs.FileMode) (change, error) {
	var empty change
	if !w.options.Write || name == "." || w.check(name, previous == "") != nil {
		return empty, errPath
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if len(text) > maxFile || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return empty, errors.New("workspace: expected UTF-8 text up to 1 MiB")
	}
	dir := path.Dir(name)
	if previous == "" {
		if _, err := w.root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return empty, errors.New("workspace: destination exists or is unavailable")
		}
		if err := w.root.MkdirAll(dir, 0700); err != nil {
			return empty, errPath
		}
	}
	if w.check(dir, false) != nil {
		return empty, errPath
	}
	parent, err := w.root.OpenRoot(dir)
	if err != nil {
		return empty, errPath
	}
	defer parent.Close()
	tmp := ".omnix-" + rand.Text()
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return empty, err
	}
	defer parent.Remove(tmp)
	if _, err = f.WriteString(text); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if previous == "" {
		err = parent.Link(tmp, path.Base(name))
	} else {
		// Serialize Workspace writers and catch concurrent host edits up to
		// publication. A hostile external writer needs OS-level isolation.
		current, perm, readErr := w.text(ctx, name)
		if readErr != nil || digest(current) != previous || perm != mode {
			return empty, ErrChanged
		}
		err = parent.Rename(tmp, path.Base(name))
	}
	if err != nil {
		return empty, err
	}
	return change{Path: name, SHA256: digest(text), Previous: previous, Bytes: len(text)}, nil
}
