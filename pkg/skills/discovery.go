package skills

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const maxSkillBytes = 1 << 20

func (l source) scan(merged map[string]*Skill) error {
	dir, err := os.OpenRoot(l.base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if l.relative != "" {
		// Open below the trusted root rather than following an absolute layer
		// path through a repository-controlled .agents or .omnix symlink.
		dir, err = dir.OpenRoot(l.relative)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer dir.Close()
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var issues []error
	// ReadDir sorts names. A directory "x" always precedes "x.md".
	for _, e := range entries {
		path := e.Name()
		name, flat := strings.CutSuffix(path, ".md")
		if e.IsDir() && !l.flatOnly {
			name = path
			path = filepath.Join(path, "SKILL.md")
		} else if !flat || e.IsDir() {
			continue
		}
		if _, seen := merged[name]; seen {
			continue
		}
		text, err := readSkill(dir, path)
		if errors.Is(err, fs.ErrNotExist) && e.IsDir() {
			continue
		}
		var skill *Skill
		if err == nil {
			skill, err = parseSkill(name, filepath.Join(l.Dir, path), text, l.Rank)
		}
		if err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", path, err))
		}
		// A broken override still shadows lower-authority definitions.
		merged[name] = skill
	}
	return errors.Join(issues...)
}

func readSkill(dir *os.Root, path string) (string, error) {
	info, err := dir.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular skill file")
	}
	f, err := dir.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSkillBytes {
		return "", fmt.Errorf("expected a regular file up to %d bytes", maxSkillBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSkillBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSkillBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("expected UTF-8 text up to 1 MiB without NUL bytes")
	}
	return string(data), nil
}
