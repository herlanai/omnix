package main

import (
	"context"
	"strings"
	"testing"

	"github.com/herlanai/omnix"
)

func TestReview(t *testing.T) {
	model := omnix.ModelFunc(func(_ context.Context, r omnix.Request) (omnix.Reply, error) {
		if len(r.Tools) > 0 || len(r.Messages) != 1 {
			t.Error("incorrect role isolation")
		}
		var answer string
		switch {
		case strings.Contains(r.System, "usability"):
			answer = "easier"
		case strings.Contains(r.System, "reliability"):
			answer = "safer"
		default:
			if !strings.Contains(r.Messages[0].Text, "easier") || !strings.Contains(r.Messages[0].Text, "safer") {
				t.Error("missing review")
			}
			answer = "combined"
		}
		return omnix.Reply{Text: answer}, nil
	})
	if answer, err := review(t.Context(), model, "export"); err != nil || answer != "combined" {
		t.Fatal(answer, err)
	}
}
