package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestCurrentTimeUsesOneFreshReadingPerCall(t *testing.T) {
	// In New York the same wall time occurs twice when daylight saving ends.
	instant := time.Date(2025, 11, 2, 5, 30, 0, 0, time.UTC)
	var count int
	clock := currentTimeTool(time.UTC, func() time.Time {
		count++
		return instant
	})
	if !clock.ParallelSafe || clock.Name != "get_current_time" {
		t.Fatalf("unexpected tool definition: %+v", clock)
	}
	p := NewPipeline().WithTool(clock)
	for _, tc := range []struct{ zone, datetime, offset string }{
		{"America/New_York", "2025-11-02T01:30:00-04:00", "-04:00"},
		{"America/New_York", "2025-11-02T01:30:00-05:00", "-05:00"},
		{"UTC", "2025-11-02T07:30:00Z", "+00:00"},
	} {
		res := p.Run(t.Context(), &ToolCallRequest{Tool: CurrentTimeName, Input: map[string]any{"timezone": tc.zone}}, nil)
		want := CurrentTime{DateTime: tc.datetime, Weekday: "Sunday", TimeZone: tc.zone, UTCOffset: tc.offset, UnixSeconds: instant.Unix()}
		if res.IsError || res.Value != want {
			t.Fatalf("got %+v, want %+v", res, want)
		}
		instant = instant.Add(time.Hour)
	}
	if count != 3 {
		t.Fatalf("read clock %d times for 3 calls", count)
	}
}

func TestCurrentTimeDateBoundaryAndDefault(t *testing.T) {
	instant := time.Date(2025, 12, 31, 18, 30, 0, 0, time.UTC)
	p := NewPipeline().SetPooled(true).WithTool(currentTimeTool(time.UTC, func() time.Time { return instant }))
	for _, tc := range []struct {
		input map[string]any
		want  CurrentTime
	}{
		{map[string]any{"timezone": "Asia/Kathmandu"}, CurrentTime{"2026-01-01T00:15:00+05:45", "Thursday", "Asia/Kathmandu", "+05:45", instant.Unix()}},
		{map[string]any{"timezone": "Asia/Shanghai"}, CurrentTime{"2026-01-01T02:30:00+08:00", "Thursday", "Asia/Shanghai", "+08:00", instant.Unix()}},
		{nil, CurrentTime{"2025-12-31T18:30:00Z", "Wednesday", "UTC", "+00:00", instant.Unix()}},
	} {
		got := p.Run(t.Context(), &ToolCallRequest{Tool: CurrentTimeName, Input: tc.input}, nil)
		if got.IsError || got.Value != tc.want {
			t.Fatalf("got %+v, want %+v", got, tc.want)
		}
	}
}

func TestCurrentTimeFactoryDefaults(t *testing.T) {
	userZone := time.FixedZone("user", -7*60*60)
	for _, tc := range []struct {
		tool *Tool
		loc  *time.Location
	}{
		{NewCurrentTimeTool(), time.Local},
		{NewCurrentTimeToolIn(nil), time.Local},
		{NewCurrentTimeToolIn(userZone), userZone},
	} {
		before := time.Now().Unix()
		got := NewPipeline().WithTool(tc.tool).Run(t.Context(), &ToolCallRequest{Tool: CurrentTimeName, Input: map[string]any{}}, nil)
		after := time.Now().Unix()
		r, ok := got.Value.(CurrentTime)
		if got.IsError || !ok || r.TimeZone != tc.loc.String() || r.UnixSeconds < before || r.UnixSeconds > after ||
			r.DateTime != time.Unix(r.UnixSeconds, 0).In(tc.loc).Format(time.RFC3339) {
			t.Fatalf("default %s: %+v", tc.loc, got)
		}
	}
}

func TestCurrentTimeRejectsInvalidAndDeniedCalls(t *testing.T) {
	clock := currentTimeTool(time.UTC, func() time.Time {
		t.Error("clock read for a rejected call")
		return time.Time{}
	})
	p := NewPipeline().WithTool(clock)
	for _, input := range []map[string]any{
		{"timezone": "Invalid/Zone"}, {"timezone": "Local"}, {"timezone": ""},
		{"timezone": "   "}, {"timezone": nil}, {"timezone": 8}, {"timezone": strings.Repeat("a", 129)},
		{"timezone": "../etc/localtime"}, {"time": "now"},
	} {
		r := p.Run(t.Context(), &ToolCallRequest{Tool: CurrentTimeName, Input: input}, nil)
		if !r.IsError || r.Error == "" || r.Value != nil {
			t.Errorf("accepted %+v: %+v", input, r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := clock.Execute(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled tool: %v", err)
	}
	denied := WithAllowedTools(t.Context(), []string{})
	if r := p.Run(denied, &ToolCallRequest{Tool: CurrentTimeName}, nil); !r.IsError {
		t.Errorf("tool scope did not deny call: %+v", r)
	}
}
