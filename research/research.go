// Package research collects evidence separately from model-written claims.
// The host selects the search provider. Only returned URLs may be expanded.
package research

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix/flow"
)

type Document struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Excerpt string `json:"excerpt"`
	Date    string `json:"date,omitempty"`
}

type Provider interface {
	Search(ctx context.Context, query string, limit int) ([]Document, error)
}

// Fetcher is optional. It is invoked only for links already returned by
// Search, never for an arbitrary address supplied by the model.
type Fetcher interface {
	Fetch(context.Context, string) (string, error)
}

// Local ranks explicitly supplied documents by literal term occurrences.
// Every whitespace-separated term must match. No filesystem or network I/O.
type Local []Document

func (docs Local) Search(ctx context.Context, q string, limit int) ([]Document, error) {
	if err := validate(q, limit); err != nil {
		return nil, err
	}
	terms := strings.Fields(strings.ToLower(q))
	type hit struct{ index, score int }
	var ranked []hit
	for i, d := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		title, excerpt := strings.ToLower(d.Title), strings.ToLower(d.Excerpt)
		score := 0
		for _, term := range terms {
			n := strings.Count(title, term)*5 + strings.Count(excerpt, term)
			if n == 0 {
				score = 0
				break
			}
			score += n
		}
		if score > 0 {
			ranked = append(ranked, hit{i, score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	var out []Document
	for _, r := range ranked[:min(len(ranked), limit)] {
		out = append(out, docs[r.index])
	}
	return out, nil
}

type Request struct {
	Queries    []string `json:"queries" doc:"1 to 6 distinct search queries, up to 128 characters each."`
	PerQuery   int      `json:"per_query,omitempty" doc:"1 to 10 results per query. Default 5."`
	MaxSources int      `json:"max_sources,omitempty" doc:"1 to 30 total unique sources. Default 12."`
	Expand     int      `json:"expand,omitempty" doc:"Fetch full excerpts for the first N results, up to 5, on providers supporting fetch."`
}

type Source struct {
	ID string `json:"id"`
	Document
	Queries  []string `json:"queries"`
	Expanded bool     `json:"expanded,omitempty"`
}

type Evidence struct {
	Collected time.Time `json:"collected"`
	Queries   []string  `json:"queries"`
	Sources   []Source  `json:"sources"`
	Uncovered []string  `json:"uncovered,omitempty"`
}

var ErrNoEvidence = errors.New("research: no usable sources")

func validate(q string, n int) error {
	if strings.TrimSpace(q) == "" || utf8.RuneCountInString(q) > 128 || n < 1 || n > 10 {
		return errors.New("research: expected 1..128 characters and 1..10 hits")
	}
	return nil
}

func canonical(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Hostname() == "" || len(link) > 4096 || (u.Scheme != "https" && u.Scheme != "http") || strings.ContainsAny(link, "\r\n\t <>") {
		return "", errors.New("research: invalid source URL")
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

func excerpt(s string, n int) string {
	s = strings.TrimSpace(s)
	for i := range s {
		if n == 0 {
			return s[:i] + "…"
		}
		n--
	}
	return s
}

// Collect runs at most three searches concurrently. Rank-major merge lets
// later queries contribute before earlier ones consume the entire allowance.
// A query without retained evidence is recorded as uncovered.
func Collect(ctx context.Context, p Provider, r Request) (Evidence, error) {
	var empty Evidence
	if r.PerQuery == 0 {
		r.PerQuery = 5
	}
	if r.MaxSources == 0 {
		r.MaxSources = 12
	}
	if p == nil || len(r.Queries) < 1 || len(r.Queries) > 6 || r.MaxSources < 1 || r.MaxSources > 30 || r.Expand < 0 || r.Expand > min(5, r.MaxSources) {
		return empty, errors.New("research: invalid provider or collection limits")
	}
	fetcher, ok := p.(Fetcher)
	if r.Expand != 0 && !ok {
		return empty, errors.New("research: this provider cannot expand sources")
	}
	var jobs []flow.Node[[]Document]
	used := map[string]bool{}
	out := Evidence{}
	for i, query := range r.Queries {
		q := strings.TrimSpace(query)
		if err := validate(q, r.PerQuery); err != nil {
			return empty, err
		}
		lower := strings.ToLower(q)
		if used[lower] {
			return empty, errors.New("research: duplicate query")
		}
		used[lower] = true
		out.Queries = append(out.Queries, q)
		jobs = append(jobs, flow.Node[[]Document]{Name: fmt.Sprintf("query %d", i+1), Run: func(ctx context.Context, _ [][]Document) ([]Document, error) { return p.Search(ctx, q, r.PerQuery) }})
	}
	parallel := 3
	if opt, ok := p.(interface{ SearchParallelism() int }); ok {
		parallel = max(1, min(3, opt.SearchParallelism()))
	}
	results, err := flow.Run(ctx, jobs, flow.Options{Parallel: parallel})
	if err != nil {
		return empty, err
	}
	links := map[string]int{}
	covered := map[string]bool{}
	for k := 0; k < r.PerQuery; k++ {
		for i, resp := range results {
			if k >= len(resp.Value) {
				continue
			}
			d := resp.Value[k]
			key, err := canonical(d.URL)
			if err != nil || strings.TrimSpace(d.Title) == "" {
				continue
			}
			q := out.Queries[i]
			if pos, found := links[key]; found {
				src := &out.Sources[pos]
				if !slices.Contains(src.Queries, q) {
					src.Queries = append(src.Queries, q)
				}
				covered[q] = true
				continue
			}
			if len(out.Sources) == r.MaxSources {
				continue
			}
			d.Title = excerpt(d.Title, 300)
			d.Excerpt = excerpt(d.Excerpt, 1200)
			d.Date = excerpt(d.Date, 64)
			links[key] = len(out.Sources)
			covered[q] = true
			out.Sources = append(out.Sources, Source{ID: fmt.Sprintf("S%d", len(out.Sources)+1), Document: d, Queries: []string{q}})
		}
	}
	if len(out.Sources) == 0 {
		return empty, ErrNoEvidence
	}
	for _, q := range out.Queries {
		if !covered[q] {
			out.Uncovered = append(out.Uncovered, q)
		}
	}
	if r.Expand > 0 {
		var fetches []flow.Node[string]
		for _, src := range out.Sources[:min(r.Expand, len(out.Sources))] {
			fetches = append(fetches, flow.Node[string]{Name: src.ID, Run: func(ctx context.Context, _ []string) (string, error) { return fetcher.Fetch(ctx, src.URL) }})
		}
		fetched, err := flow.Run(ctx, fetches, flow.Options{Parallel: 3})
		if err != nil {
			return empty, err
		}
		for i, f := range fetched {
			content := excerpt(f.Value, 6000)
			if content == "" {
				return empty, fmt.Errorf("research: empty body for %s", f.Name)
			}
			out.Sources[i].Excerpt = content
			out.Sources[i].Expanded = true
		}
	}
	out.Collected = time.Now().UTC()
	return out, ctx.Err()
}
