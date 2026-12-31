package studio

import (
	"context"
	"errors"
	"fmt"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/deck"
	"github.com/herlanai/omnix/research"
)

func (s *Studio) search(ctx context.Context, q research.Request) (omnix.Delivery, error) {
	e, err := research.Collect(ctx, s.cfg.Search, q)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return s.saveEvidence(ctx, e)
}

type evidencePart struct {
	Evidence string   `json:"evidence" doc:"Location of a search result file."`
	IDs      []string `json:"ids,omitempty" doc:"Optional IDs to keep, in order. Omit for all sources."`
}
type mergeInput struct {
	Rounds []evidencePart `json:"rounds" doc:"Two to six search results, with at most 30 unique sources in total."`
}

func (s *Studio) mergeEvidence(ctx context.Context, q mergeInput) (omnix.Delivery, error) {
	if len(q.Rounds) < 2 || len(q.Rounds) > 6 {
		return omnix.Delivery{}, errors.New("expected 2..6 sets of saved evidence")
	}
	var rounds []research.Evidence
	for _, part := range q.Rounds {
		e, err := readJSON[research.Evidence](ctx, s, "evidence", part.Evidence)
		if err != nil {
			return omnix.Delivery{}, err
		}
		if len(part.IDs) > 0 {
			e.Sources, err = e.Cite(part.IDs)
			if err != nil {
				return omnix.Delivery{}, err
			}
		}
		rounds = append(rounds, e)
	}
	e, err := research.Merge(rounds...)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return s.saveEvidence(ctx, e)
}

func (s *Studio) saveEvidence(ctx context.Context, e research.Evidence) (omnix.Delivery, error) {
	a, err := s.store.JSON(ctx, "evidence", e)
	if err != nil {
		return omnix.Delivery{}, err
	}
	for i, src := range e.Sources {
		runes := []rune(src.Excerpt)
		if len(runes) > 240 {
			e.Sources[i].Excerpt = string(runes[:240]) + "…"
		}
	}
	return deliver(a, e), nil
}

type sourceInput struct {
	Evidence string `json:"evidence" doc:"Location of a saved evidence file."`
	ID       string `json:"id" doc:"Source ID in the selected evidence file."`
}

func (s *Studio) readSource(ctx context.Context, q sourceInput) (research.Source, error) {
	e, err := readJSON[research.Evidence](ctx, s, "evidence", q.Evidence)
	if err != nil {
		return research.Source{}, err
	}
	sources, err := e.Cite([]string{q.ID})
	if err != nil {
		return research.Source{}, err
	}
	return sources[0], nil
}

type reportInput struct {
	Evidence string             `json:"evidence"`
	Title    string             `json:"title"`
	Sections []research.Section `json:"sections"`
}

func (s *Studio) writeReport(ctx context.Context, q reportInput) (omnix.Delivery, error) {
	e, err := readJSON[research.Evidence](ctx, s, "evidence", q.Evidence)
	if err != nil {
		return omnix.Delivery{}, err
	}
	b, err := e.Markdown(q.Title, q.Sections)
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.Put(ctx, "report", "md", "text/markdown", b)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return deliver(a, nil), nil
}

type slideInput struct {
	Title    string   `json:"title" doc:"Short one-line headline."`
	Body     string   `json:"body,omitempty" doc:"A paragraph, or a short summary above the chart or points."`
	Points   []string `json:"points,omitempty" doc:"Up to five concise items. Mutually exclusive with chart and image."`
	Analysis string   `json:"analysis,omitempty" doc:"Analysis JSON with 1..10 groups for an editable chart."`
	Image    string   `json:"image,omitempty" doc:"A saved local image file."`
	Sources  []string `json:"sources,omitempty" doc:"Source IDs for speaker notes. Required for non-chart slides when evidence is set."`
}

type deckInput struct {
	Title    string       `json:"title"`
	Subtitle string       `json:"subtitle,omitempty"`
	Evidence string       `json:"evidence,omitempty"`
	Slides   []slideInput `json:"slides" doc:"1 to 50 content slides. A title slide is added automatically."`
}

func (s *Studio) makeDeck(ctx context.Context, q deckInput) (omnix.Delivery, error) {
	var empty omnix.Delivery
	if len(q.Slides) == 0 || len(q.Slides) > 50 {
		return empty, errors.New("expected 1..50 content slides")
	}
	d := deck.Presentation{Title: q.Title, Subtitle: q.Subtitle}
	var e research.Evidence
	var err error
	if q.Evidence != "" {
		e, err = readJSON[research.Evidence](ctx, s, "evidence", q.Evidence)
		if err != nil {
			return empty, err
		}
	}
	var total int
	for i, item := range q.Slides {
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		slide := deck.Slide{Title: item.Title, Body: item.Body, Points: item.Points}
		if item.Analysis != "" {
			result, err := readJSON[data.Report](ctx, s, "analysis", item.Analysis)
			if err != nil {
				return empty, err
			}
			slide.Chart = &result
			slide.Notes = append(slide.Notes, fmt.Sprintf("%s\nDataset SHA-256 %s\n%d matching rows. %d of %d groups displayed.", item.Analysis, result.SourceSHA256, result.Matched, len(result.Groups), result.GroupCount))
		}
		if item.Image != "" {
			slide.Image, err = s.store.Read(ctx, "image", item.Image, 24<<20)
			if err != nil {
				return empty, err
			}
			total += len(slide.Image)
			if total > 32<<20 {
				return empty, errors.New("combined images exceed 32 MiB")
			}
			slide.Notes = append(slide.Notes, item.Image)
		}
		if len(item.Sources) > 0 || (q.Evidence != "" && item.Analysis == "") {
			sources, err := e.Cite(item.Sources)
			if err != nil {
				return empty, fmt.Errorf("slide %d: %w", i+2, err)
			}
			for _, source := range sources {
				slide.Notes = append(slide.Notes, source.ID+" "+source.Title+"\n"+source.URL)
			}
		}
		d.Slides = append(d.Slides, slide)
	}
	b, err := d.Bytes()
	if err != nil {
		return empty, err
	}
	a, err := s.store.Put(ctx, "pptx", "pptx", deck.MIME, b)
	if err != nil {
		return empty, err
	}
	return deliver(a, map[string]int{"slides": len(d.Slides) + 1}), nil
}
