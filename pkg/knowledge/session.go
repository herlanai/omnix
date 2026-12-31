package knowledge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	SearchName = "search_knowledge"
	ReadName   = "read_knowledge"
	// A reference always identifies one immutable version of a passage.
	// Refuse additional sources instead of recycling citations mid-answer.
	maxSources    = 64
	maxChunkBytes = 256 << 10
)

// Options limits how much material reaches the model in one tool result.
// Limits apply to passage text in Unicode code points, excluding metadata.
type Options struct {
	// TopK defaults to 5 and must be between 1 and 10.
	TopK int
	// PreviewRunes defaults to 400 per search hit (maximum 2000).
	PreviewRunes int
	// PageRunes defaults to 1600 per read (maximum 8000).
	PageRunes int
}

// Source is a compact preview for the model and UI. Ref is local to a
// Session. Resolve returns the corresponding full passage and provider IDs.
type Source struct {
	Ref        string  `json:"ref"`
	Title      string  `json:"title"`
	Score      float64 `json:"score"`
	Preview    string  `json:"preview"`
	Truncated  bool    `json:"truncated"`
	NextOffset int     `json:"next_offset,omitempty"`
}

// Page is a slice of the original passage, never another remote search.
type Page struct {
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset,omitempty"`
}

// Session scopes references to one principal and corpus. Start a new
// session on a change of user, corpus or permissions. No global cache.
type Session struct {
	retriever Retriever
	options   Options
	mu        sync.RWMutex
	sources   []Source
	chunks    map[string]Chunk
}

func NewSession(r Retriever, opts Options) (*Session, error) {
	if r == nil {
		return nil, errors.New("knowledge: missing retriever")
	}
	if opts.TopK == 0 {
		opts.TopK = 5
	}
	if opts.PreviewRunes == 0 {
		opts.PreviewRunes = 400
	}
	if opts.PageRunes == 0 {
		opts.PageRunes = 1600
	}
	if opts.TopK < 1 || opts.TopK > 10 || opts.PreviewRunes < 1 || opts.PreviewRunes > 2000 || opts.PageRunes < 1 || opts.PageRunes > 8000 {
		return nil, errors.New("knowledge: invalid search or display limit")
	}
	return &Session{retriever: r, options: opts, chunks: make(map[string]Chunk)}, nil
}

// Search publishes a bounded set of unique results in provider rank order.
// The same chunk appearing in two searches keeps its citation even if its
// score changes. A changed passage receives a new citation.
func (s *Session) Search(ctx context.Context, query string) ([]Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 4096 {
		return nil, errors.New("knowledge: query must contain 1 to 4096 characters")
	}
	hits, err := s.retriever.Search(ctx, query, s.options.TopK)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Source, 0, s.options.TopK)
	known := make(map[Chunk]Source, len(s.sources))
	for _, src := range s.sources {
		key := s.chunks[src.Ref]
		key.Score = 0
		known[key] = src
	}
	seen := make(map[Chunk]bool)
	pending := make(map[string]Chunk)
	for _, hit := range hits[:min(len(hits), s.options.TopK)] {
		if strings.TrimSpace(hit.Content) == "" {
			continue
		}
		if strings.TrimSpace(hit.ID) == "" || strings.TrimSpace(hit.DocumentID) == "" || len(hit.ID)+len(hit.DocumentID)+len(hit.DatasetID)+len(hit.Title) > 8192 ||
			!utf8.ValidString(hit.ID) || !utf8.ValidString(hit.DocumentID) || !utf8.ValidString(hit.DatasetID) || !utf8.ValidString(hit.Title) ||
			len(hit.Content) > maxChunkBytes || !utf8.ValidString(hit.Content) || math.IsNaN(hit.Score) || math.IsInf(hit.Score, 0) {
			return nil, errors.New("knowledge: invalid or oversized passage")
		}
		key := hit
		key.Score = 0
		if seen[key] {
			continue
		}
		seen[key] = true
		src, exists := known[key]
		if !exists {
			if len(s.sources)+len(pending) >= maxSources {
				return nil, errors.New("knowledge: source limit reached, use the existing references")
			}
			src.Ref = "K" + strconv.Itoa(len(s.sources)+len(pending)+1)
			src.Title, _ = page(hit.Title, 0, 160)
			src.Preview, src.NextOffset = page(hit.Content, 0, s.options.PreviewRunes)
			src.Truncated = src.NextOffset > 0
			pending[src.Ref] = hit
		}
		src.Score = hit.Score
		out = append(out, src)
	}
	for _, src := range out {
		if hit, ok := pending[src.Ref]; ok {
			s.sources = append(s.sources, src)
			s.chunks[src.Ref] = hit
		}
	}
	return out, nil
}

// Sources returns a copy of the previews in citation order.
func (s *Session) Sources() []Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Source{}, s.sources...)
}

func (s *Session) Resolve(ref string) (Chunk, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.chunks[ref]
	return c, ok
}

// Read accesses only sources retrieved by this session. Offsets count runes.
func (s *Session) Read(ref string, offset int) (Page, error) {
	c, ok := s.Resolve(ref)
	if !ok {
		return Page{}, errors.New("knowledge: unknown source, search first")
	}
	if offset < 0 || offset >= utf8.RuneCountInString(c.Content) {
		return Page{}, errors.New("knowledge: offset outside the source, use next_offset from the last result")
	}
	body, next := page(c.Content, offset, s.options.PageRunes)
	title, _ := page(c.Title, 0, 160)
	return Page{Ref: ref, Title: title, Content: body, Offset: offset, NextOffset: next}, nil
}

func page(text string, offset, size int) (string, int) {
	var start, n int
	for i := range text {
		if n == offset {
			start = i
		}
		if n == offset+size {
			return text[start:i], n
		}
		n++
	}
	return text[start:], 0
}

var citation = regexp.MustCompile(`\[([Kk][0-9]+)\]`)

// CheckCitations validates the existence of [K1]-style references. It does
// not establish whether a cited passage entails a claim. Set required=false
// for an abstention, which may still not contain invented references.
func (s *Session) CheckCitations(answer string, required bool) error {
	refs := citation.FindAllStringSubmatch(answer, -1)
	if required && len(refs) == 0 {
		return errors.New("knowledge: missing source citation")
	}
	for _, m := range refs {
		if _, ok := s.Resolve(m[1]); !ok {
			return fmt.Errorf("knowledge: unknown citation %.20s", m[0])
		}
	}
	return nil
}
