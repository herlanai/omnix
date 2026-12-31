package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Document is UTF-8 text supplied by the host. ID must be unique in a corpus.
type Document struct {
	ID, Title, Content string
}

// Local is an immutable lexical index for small offline collections. Search
// scores are relative to this collection, not probabilities of correctness.
type Local struct {
	passages []localPassage
	df       map[string]int
	avgLen   float64
}

type localPassage struct {
	chunk  Chunk
	freq   map[string]int
	length int
}

var _ Retriever = (*Local)(nil)

// NewLocal splits documents at Markdown headings and paragraph boundaries,
// then indexes Latin words, numbers and adjacent Han character pairs.
func NewLocal(docs []Document) (*Local, error) {
	index := &Local{df: make(map[string]int)}
	ids := map[string]bool{}
	for _, doc := range docs {
		if strings.TrimSpace(doc.ID) == "" || strings.ContainsRune(doc.ID, 0) ||
			!utf8.ValidString(doc.ID) || !utf8.ValidString(doc.Title) || !utf8.ValidString(doc.Content) ||
			strings.TrimSpace(doc.Content) == "" {
			return nil, errors.New("knowledge: local documents require an ID, nonempty content and valid UTF-8")
		}
		if ids[doc.ID] {
			return nil, fmt.Errorf("knowledge: duplicate document ID %q", doc.ID)
		}
		ids[doc.ID] = true
		title := localTerms(doc.Title, true)
		seen := map[string]bool{}
		for _, content := range localChunks(doc.Content) {
			// Identical passages within one document share a citation. Inserting
			// or reordering unrelated documents cannot renumber them.
			if seen[content] {
				continue
			}
			seen[content] = true
			sum := sha256.Sum256([]byte(doc.ID + "\x00" + content))
			chunk := Chunk{ID: fmt.Sprintf("%x", sum[:12]), DatasetID: "local",
				DocumentID: doc.ID, Title: doc.Title, Content: content}
			terms := localTerms(content, true)
			freq := make(map[string]int)
			for _, term := range terms {
				freq[term]++
			}
			for _, term := range title {
				freq[term] += 2
			}
			for term := range freq {
				index.df[term]++
			}
			length := max(1, len(terms)+len(title))
			index.passages = append(index.passages, localPassage{chunk, freq, length})
			index.avgLen += float64(length)
		}
	}
	index.avgLen /= float64(max(1, len(index.passages)))
	return index, nil
}

// Search returns up to limit passages with lexical evidence for the query.
// The query's term order fixes floating-point accumulation order across runs.
func (l *Local) Search(ctx context.Context, query string, limit int) ([]Chunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, errors.New("knowledge: search limit must be positive")
	}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 4096 {
		return nil, errors.New("knowledge: query must be valid UTF-8 up to 4096 characters")
	}
	terms := localTerms(strings.TrimSpace(query), false)
	idf := map[string]float64{}
	keys := terms[:0]
	for _, key := range terms {
		df := l.df[key]
		if df > 0 && idf[key] == 0 {
			idf[key] = math.Log1p((float64(len(l.passages)-df) + 0.5) / (float64(df) + 0.5))
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	// BM25 term saturation and length normalization.
	const k1, b = 1.2, 0.75
	var hits []Chunk
	for _, p := range l.passages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		norm := k1 * (1 - b + b*float64(p.length)/l.avgLen)
		var rank float64
		for _, key := range keys {
			tf := float64(p.freq[key])
			rank += idf[key] * tf * (k1 + 1) / (tf + norm)
		}
		if rank > 0 {
			hit := p.chunk
			hit.Score = rank / (1 + rank)
			hits = append(hits, hit)
		}
	}
	slices.SortFunc(hits, func(a, b Chunk) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.DocumentID, b.DocumentID), cmp.Compare(a.ID, b.ID))
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return slices.Clone(hits[:min(len(hits), limit)]), nil
}

// Index single Han characters for one-character queries, but only match
// adjacent pairs for longer runs so unrelated words sharing one glyph miss.
func localTerms(text string, index bool) []string {
	var terms []string
	add := func(word string) {
		switch word {
		case "a", "an", "the", "is", "are", "and", "of", "to", "for", "what", "how",
			"in", "on", "at", "with", "can", "do", "does", "i", "my", "please",
			"的", "了", "是", "吗":
			return
		}
		terms = append(terms, word)
	}
	// Split on common question phrases before building pairs. Otherwise
	// “如何重启” and “如何重置” match both “如何” and the accidental “何重”.
	if !index {
		text = localQuestions.Replace(text)
	}
	rs := []rune(strings.ToLower(text))
	for i := 0; i < len(rs); {
		start := i
		if unicode.Is(unicode.Han, rs[i]) {
			for i < len(rs) && unicode.Is(unicode.Han, rs[i]) {
				if i > start {
					add(string(rs[i-1 : i+1]))
				}
				if index {
					add(string(rs[i]))
				}
				i++
			}
			// A query such as “借用多少天” leaves an isolated unit after
			// filtering. Only expand to single characters on an explicit
			// one-character query.
			if !index && len(rs) == 1 {
				add(string(rs[start]))
			}
			continue
		}
		for i < len(rs) && !unicode.Is(unicode.Han, rs[i]) && (unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i])) {
			i++
		}
		if i == start {
			i++
		} else {
			add(string(rs[start:i]))
		}
	}
	return terms
}

var localQuestions = strings.NewReplacer(
	"请问", " ", "如何", " ", "什么", " ", "怎么", " ", "是否", " ", "多少", " ",
	"多久", " ", "需要", " ", "可以", " ", "哪些", " ",
)

const localChunkRunes = 512

func localChunks(text string) []string {
	var chunks []string
	section := func(s string) {
		remaining := []rune(strings.TrimSpace(s))
		for len(remaining) > 0 {
			end := min(localChunkRunes, len(remaining))
			next := end
			if end < len(remaining) {
				// Prefer paragraphs, then sentence or word boundaries. On
				// unbroken text overlap the cut to keep terms crossing it.
				next -= 32
			outer:
				for _, breaks := range []string{"\n", "。！？.!?", " \t"} {
					for i := end - 1; i >= localChunkRunes/2; i-- {
						if strings.ContainsRune(breaks, remaining[i]) {
							end, next = i+1, i+1
							break outer
						}
					}
				}
			}
			if content := strings.TrimSpace(string(remaining[:end])); content != "" {
				chunks = append(chunks, content)
			}
			remaining = remaining[next:]
		}
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	start, offset := 0, 0
	for line := range strings.SplitAfterSeq(text, "\n") {
		name := strings.TrimSpace(line)
		tail := strings.TrimLeft(name, "#")
		if n := len(name) - len(tail); n >= 1 && n <= 6 && strings.HasPrefix(tail, " ") {
			section(text[start:offset])
			start = offset
		}
		offset += len(line)
	}
	section(text[start:])
	return chunks
}
