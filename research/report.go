package research

import (
	"errors"
	"fmt"
	"html"
	"strings"
)

type Section struct {
	Heading string   `json:"heading"`
	Text    string   `json:"text" doc:"A synthesized claim in plain text. Do not include links or citation markers."`
	Sources []string `json:"sources" doc:"One or more source IDs from the selected evidence file, e.g. S1."`
}

// Cite binds a claim to one or more real source records in this collection.
// Checking whether the claim follows from them remains a separate task.
func (e Evidence) Cite(ids []string) ([]Source, error) {
	if len(ids) == 0 {
		return nil, errors.New("research: every claim needs a source")
	}
	byID := make(map[string]Source, len(e.Sources))
	for i, s := range e.Sources {
		if s.ID != fmt.Sprintf("S%d", i+1) {
			return nil, errors.New("research: inconsistent source IDs")
		}
		if _, err := canonical(s.URL); err != nil {
			return nil, err
		}
		byID[s.ID] = s
	}
	var refs []Source
	for _, id := range ids {
		s, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("research: invalid or repeated source %q", id)
		}
		refs = append(refs, s)
		delete(byID, id)
	}
	return refs, nil
}

var escapeMD = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_", "`", "\\`", "#", "\\#", "|", "\\|")

func plain(s string) string {
	return escapeMD.Replace(html.EscapeString(strings.Join(strings.Fields(s), " ")))
}

// Markdown emits reference links from evidence records only. Free text is
// escaped to prevent embedded links, images or HTML in untrusted titles.
func (e Evidence) Markdown(title string, sections []Section) ([]byte, error) {
	if strings.TrimSpace(title) == "" || len(sections) == 0 || len(sections) > 50 {
		return nil, errors.New("research: title and 1..50 sections required")
	}
	var buf strings.Builder
	fmt.Fprintf(&buf, "# %s\n\n", plain(title))
	cited := map[string]bool{}
	for _, s := range sections {
		if strings.TrimSpace(s.Heading) == "" || strings.TrimSpace(s.Text) == "" {
			return nil, errors.New("research: section needs a heading and text")
		}
		refs, err := e.Cite(s.Sources)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&buf, "## %s\n\n%s", plain(s.Heading), plain(s.Text))
		for _, r := range refs {
			fmt.Fprintf(&buf, " [%s](<%s>)", r.ID, r.URL)
			cited[r.ID] = true
		}
		buf.WriteString("\n\n")
	}
	buf.WriteString("---\n\n")
	for _, r := range e.Sources {
		if cited[r.ID] {
			fmt.Fprintf(&buf, "- **%s** [%s](<%s>)\n", r.ID, plain(r.Title), r.URL)
		}
	}
	return []byte(buf.String()), nil
}
