package skills

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"
)

func parseSkill(name, path, text string, rank int) (*Skill, error) {
	s := &Skill{Name: name, Path: path, Rank: rank, ModelInvocable: true, UserInvocable: true}
	text = strings.TrimPrefix(text, "\ufeff")
	first, rest, _ := strings.Cut(strings.TrimLeft(text, " \t\r\n"), "\n")
	if strings.TrimSpace(first) == "---" {
		if !IsName(name) {
			return nil, fmt.Errorf("invalid skill name %q", name)
		}
		if err := s.parseHeader(rest); err != nil {
			return nil, err
		}
	} else {
		s.parseLegacy(text)
	}
	// Planners receive scheduling metadata only, never worker instructions.
	if s.Schedule != "" && s.Description == "" {
		s.Description = s.Name
	}
	if s.Description == "" {
		s.Description, _, _ = strings.Cut(strings.TrimSpace(s.Content), "\n")
		s.Description = strings.TrimSpace(s.Description)
	}
	if s.Schedule != "" && strings.TrimSpace(s.Content) == "" {
		return nil, errors.New("scheduled skill has no instructions")
	}
	return s, nil
}

func (s *Skill) parseHeader(text string) error {
	// A delimiter must occupy its own unindented line. An indented --- may
	// be part of a YAML block scalar, and later Markdown rules belong to the body.
	for rest := text; rest != ""; {
		line, next, _ := strings.Cut(rest, "\n")
		if strings.TrimRight(line, " \t\r") == "---" {
			header := text[:len(text)-len(rest)]
			s.Content = next
			return s.decodeHeader(header)
		}
		rest = next
	}
	return errors.New("missing closing --- for skill frontmatter")
}

func (s *Skill) decodeHeader(header string) error {
	// Decode to native YAML types to reject ambiguous values such as a
	// string "false" or null in a permission field. Ignore extension keys.
	var fields map[string]any
	decoder := yaml.NewDecoder(strings.NewReader(header))
	if err := decoder.Decode(&fields); err != nil && err != io.EOF {
		return fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("expected a single YAML document")
	}
	name := s.Name
	for _, field := range []struct {
		key string
		out *string
	}{{"name", &name}, {"description", &s.Description}, {"schedule", &s.Schedule}} {
		if value, found := fields[field.key]; found {
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("%s must be a string", field.key)
			}
			*field.out = strings.TrimSpace(text)
		}
	}
	if name != s.Name {
		return fmt.Errorf("declared name %q does not match %q", name, s.Name)
	}
	disabled := false
	for _, field := range []struct {
		key string
		out *bool
	}{{"model-invocable", &s.ModelInvocable}, {"user-invocable", &s.UserInvocable}, {"disable-model-invocation", &disabled}} {
		if value, found := fields[field.key]; found {
			flag, ok := value.(bool)
			if !ok {
				return fmt.Errorf("%s must be a boolean", field.key)
			}
			*field.out = flag
		}
	}
	s.ModelInvocable = s.ModelInvocable && !disabled
	return nil
}

// Legacy Markdown files support Description: lines and invocation controls.
// Only explicit YAML frontmatter can opt a skill into scheduling.
func (s *Skill) parseLegacy(text string) {
	var body strings.Builder
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok {
			value = strings.TrimSpace(strings.TrimPrefix(value, "**"))
			switch strings.ToLower(strings.Trim(key, "* ")) {
			case "description":
				s.Description = value
				continue
			case "model-invocable":
				s.ModelInvocable = s.ModelInvocable && strings.EqualFold(value, "true")
				continue
			case "user-invocable":
				s.UserInvocable = s.UserInvocable && strings.EqualFold(value, "true")
				continue
			case "disable-model-invocation":
				s.ModelInvocable = s.ModelInvocable && strings.EqualFold(value, "false")
				continue
			}
		}
		// Honor legacy denial markers embedded in list items or comments.
		lower := strings.ToLower(line)
		if strings.Contains(lower, "model-invocable: false") {
			s.ModelInvocable = false
			continue
		}
		if strings.Contains(lower, "user-invocable: false") {
			s.UserInvocable = false
			continue
		}
		body.WriteString(line)
	}
	s.Content = body.String()
}
