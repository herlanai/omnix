package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/chart"
	"github.com/herlanai/omnix/data"
)

type tableInfo struct {
	Name    string     `json:"name"`
	Rows    int        `json:"rows"`
	Columns []string   `json:"columns"`
	Sample  [][]string `json:"sample"`
	Sheet   string     `json:"sheet,omitempty"`
}

func (s *Studio) listData(_ context.Context, _ struct{}) ([]tableInfo, error) {
	var out []tableInfo
	for _, name := range slices.Sorted(maps.Keys(s.cfg.Tables)) {
		t := s.cfg.Tables[name]
		preview := t.Page(0, 3)
		for i, row := range preview {
			for j, cell := range row {
				if len(cell) > 240 {
					v := []rune(cell)
					if len(v) > 120 {
						preview[i][j] = string(v[:120]) + "…"
					}
				}
			}
		}
		out = append(out, tableInfo{Name: name, Rows: t.Len(), Columns: t.Columns(), Sample: preview, Sheet: t.Sheet()})
	}
	return out, nil
}

type selectInput struct {
	Table string         `json:"table"`
	Query data.Selection `json:"query"`
}

func (s *Studio) selectRows(ctx context.Context, q selectInput) (data.Rows, error) {
	table := s.cfg.Tables[q.Table]
	if table == nil {
		return data.Rows{}, errors.New("unknown table, use list_data")
	}
	rows, err := table.Select(ctx, q.Query)
	if err != nil {
		return data.Rows{}, err
	}
	// Return whole rows only. Never let a truncated JSON string look like a value.
	size := 0
	for i, row := range rows.Rows {
		b, err := json.Marshal(row)
		if err != nil {
			return data.Rows{}, err
		}
		size += len(b)
		if size > 24<<10 {
			if i == 0 {
				return data.Rows{}, errors.New("row too large, request fewer columns")
			}
			rows.Rows = rows.Rows[:i]
			rows.Indices = rows.Indices[:i]
			rows.Next = q.Query.Offset + i
			break
		}
	}
	return rows, nil
}

type analyzeInput struct {
	Table string     `json:"table" doc:"An exact name from list_data."`
	Query data.Query `json:"query"`
}

func (s *Studio) analyze(ctx context.Context, q analyzeInput) (omnix.Delivery, error) {
	table, ok := s.cfg.Tables[q.Table]
	if !ok {
		return omnix.Delivery{}, fmt.Errorf("unknown table %q, use list_data", q.Table)
	}
	r, err := table.Analyze(ctx, q.Query)
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.JSON(ctx, "analysis", r)
	if err != nil {
		return omnix.Delivery{}, err
	}
	saved := len(r.Groups)
	r.Groups = r.Groups[:min(12, saved)]
	preview := struct {
		data.Report
		Saved int `json:"saved_groups"`
	}{r, saved}
	// The model sees a bounded preview. Preserve a valid receipt and the
	// exact saved data even for an unusually long label or filter value.
	if raw, err := json.Marshal(preview); err != nil {
		return omnix.Delivery{}, err
	} else if len(raw) > 24<<10 {
		return deliver(a, map[string]any{
			"rows": r.Rows, "matched": r.Matched, "missing": r.Missing,
			"group_count": r.GroupCount, "saved_groups": saved, "preview_omitted": true,
		}), nil
	}
	return deliver(a, preview), nil
}

type pageInput struct {
	Analysis string `json:"analysis" doc:"The analysis JSON file location."`
	Offset   int    `json:"offset,omitempty" doc:"Zero-based row offset."`
}

func (s *Studio) readAnalysis(ctx context.Context, q pageInput) ([]data.Group, error) {
	r, err := readJSON[data.Report](ctx, s, "analysis", q.Analysis)
	if err != nil {
		return nil, err
	}
	if q.Offset < 0 || q.Offset >= len(r.Groups) {
		return nil, errors.New("invalid offset")
	}
	return r.Groups[q.Offset:min(len(r.Groups), q.Offset+25)], nil
}

type exportInput struct {
	Analysis string `json:"analysis"`
}

func (s *Studio) exportWorkbook(ctx context.Context, q exportInput) (omnix.Delivery, error) {
	r, err := readJSON[data.Report](ctx, s, "analysis", q.Analysis)
	if err != nil {
		return omnix.Delivery{}, err
	}
	b, err := r.Workbook()
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.Put(ctx, "xlsx", "xlsx", data.WorkbookMIME, b)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return deliver(a, nil), nil
}

type chartInput struct {
	Analysis string `json:"analysis"`
	Title    string `json:"title"`
	Note     string `json:"note,omitempty"`
}

func (s *Studio) plot(ctx context.Context, q chartInput) (*chart.Plot, error) {
	r, err := readJSON[data.Report](ctx, s, "analysis", q.Analysis)
	if err != nil {
		return nil, err
	}
	return chart.New(r, chart.Options{Title: q.Title, Note: q.Note, Font: s.cfg.Font, FontIndex: s.cfg.FontIndex})
}

func (s *Studio) chartImage(ctx context.Context, q chartInput) (omnix.Delivery, error) {
	plot, err := s.plot(ctx, q)
	if err != nil {
		return omnix.Delivery{}, err
	}
	raw, err := plot.PNG()
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.Put(ctx, "image", "png", "image/png", raw)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return deliver(a, nil), nil
}

type animateInput struct {
	Analysis string `json:"analysis"`
	Title    string `json:"title"`
	Note     string `json:"note,omitempty"`
	Seconds  int    `json:"seconds,omitempty" doc:"1 to 10 seconds. Default 4."`
}

func (s *Studio) chartVideo(ctx context.Context, q animateInput) (omnix.Delivery, error) {
	if q.Seconds == 0 {
		q.Seconds = 4
	}
	plot, err := s.plot(ctx, chartInput{q.Analysis, q.Title, q.Note})
	if err != nil {
		return omnix.Delivery{}, err
	}
	raw, err := plot.MP4(ctx, q.Seconds)
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.Put(ctx, "video", "mp4", "video/mp4", raw)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return deliver(a, map[string]int{"duration_seconds": q.Seconds, "fps": 24}), nil
}
