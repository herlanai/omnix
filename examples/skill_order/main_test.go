package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/workflow"
)

func TestOfflineSkillOrder(t *testing.T) {
	results, err := demo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 {
		t.Fatalf("got %d stages", len(results))
	}
	for i, want := range []int{1, 1, 0} {
		count := 0
		for _, event := range results[i].Log.Events() {
			if event.Type == session.EventToolCall {
				count++
			}
		}
		if count != want {
			t.Fatalf("stage %d made %d tool calls, want %d", i, count, want)
		}
	}
	review := results[2].Report
	if !strings.Contains(review.Summary, "/v1/items") || !strings.Contains(review.Summary, "/v2/items") ||
		review.Evidence != "client.go:3, server.go:3" {
		t.Fatalf("lost source evidence: %+v", review)
	}
}

func TestVerifyRoute(t *testing.T) {
	dir := t.TempDir()
	src := "package api\nconst clientPath = \"/health\"\n"
	if err := os.WriteFile(filepath.Join(dir, "client.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	verify := verifyRoute(dir, "client")
	for _, tc := range []struct {
		route, citation string
		valid           bool
	}{
		{"/health", "client.go:2", true},
		{"/other", "client.go:2", false},
		{"/health", "client.go:3", false},
		{"/health", "server.go:2", false},
	} {
		report := workflow.RoundReport{Status: workflow.StatusComplete, Summary: tc.route, Evidence: tc.citation}
		err := verify(t.Context(), workflow.StageResult{Report: report})
		if (err == nil) != tc.valid {
			t.Errorf("route %q at %s: valid=%v, err=%v", tc.route, tc.citation, tc.valid, err)
		}
	}
}
