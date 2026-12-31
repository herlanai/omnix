package bench

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/demo"
	"github.com/herlanai/omnix/model"
	"github.com/herlanai/omnix/research"
	"github.com/herlanai/omnix/studio"
	"github.com/herlanai/omnix/workspace"
)

var (
	strictRepair  = flag.Bool("force-on-repair", false, "require a missing untried tool on the next request after early completion")
	localEndpoint = flag.String("local-url", "", "opt-in Chat Completions prefix on a loopback IP")
	localModel    = flag.String("local-model", "", "model ID on the local server")
)

type exercise struct {
	name, prompt string
	tools, kinds []string
}

type observation struct {
	ForceOnRepair bool        `json:"force_on_repair"`
	Task          string      `json:"task"`
	Model         string      `json:"model"`
	Prompt        string      `json:"prompt"`
	DurationMS    int64       `json:"duration_ms"`
	Steps         int         `json:"steps"`
	Repairs       int         `json:"repairs"`
	Usage         omnix.Usage `json:"usage"`
	Reused        int         `json:"reused,omitempty"`
	Tools         []string    `json:"tools"`
	Files         []string    `json:"files"`
	Passed        bool        `json:"passed"`
	Error         string      `json:"error,omitempty"`
}

// TestLocalModel uses a real, explicitly selected loopback endpoint. It
// supplies only public or synthetic data and never reads provider API keys.
// Each exercise is independent. The test fails on any unmet requirement.
func TestLocalModel(t *testing.T) {
	if *localEndpoint == "" && *localModel == "" {
		t.Skip("requires -local-url and -local-model")
	}
	u, err := url.Parse(*localEndpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || !net.ParseIP(u.Hostname()).IsLoopback() || *localModel == "" {
		t.Fatal("use a loopback HTTP URL and an explicit model ID")
	}
	table, docs, err := demo.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err = os.WriteFile(filepath.Join(work, "fixture.txt"), []byte("The release code is WILLOW-9231.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := workspace.Open(work, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	m := model.OpenAI(model.Config{Model: *localModel, BaseURL: u.String()})
	tests := []exercise{
		{"read", "Read fixture.txt using read_file. Return the release code written in it.", []string{"read_file"}, nil},
		{"search", "Use search with the single query google/adk-go. Report the repository you found.", []string{"search"}, []string{"evidence"}},
		{"document", "Use write_document to save a Markdown memo with the heading '# Launch' and the sentence 'Meet at noon.' Then confirm.", []string{"write_document"}, []string{"document"}},
		{"analysis", "Use analyze_data on the table agents. Count rows grouped by the license column. Then report the counts.", []string{"analyze_data"}, []string{"analysis"}},
		{"deck", "Use make_deck to save a presentation titled River Lab. It needs one content slide titled Milestones with two points: Design and Delivery. Confirm when saved.", []string{"make_deck"}, []string{"pptx"}},
		{"workbook", "Use analyze_data on the table agents to count rows grouped by license. Then call export_workbook using the exact analysis filename returned by the first tool. Report the Excel file.", []string{"analyze_data", "export_workbook"}, []string{"analysis", "xlsx"}},
	}
	var results []observation
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := studio.Open(studio.Config{Dir: dir, Tables: map[string]*data.Table{"agents": table}, Search: docs})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			a, err := s.Agent(omnix.Config{Model: m, Tools: project.Tools(), Limits: omnix.Limits{Steps: 6, Calls: 6, Timeout: 2 * time.Minute, OutputTokens: 512}})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			r, err := a.Do(t.Context(), omnix.Task{ForceOnRepair: *strictRepair, Prompt: test.prompt, Allow: test.tools, Require: test.tools, Deliver: test.kinds})
			obs := observation{ForceOnRepair: *strictRepair, Task: test.name, Model: *localModel, Prompt: test.prompt, Steps: r.Steps, Repairs: r.Repairs, Usage: r.Usage, DurationMS: time.Since(start).Milliseconds()}
			for _, c := range r.Calls {
				if c.Reused {
					obs.Reused++
				}
				obs.Tools = append(obs.Tools, c.Tool)
			}
			for _, f := range r.Artifacts {
				obs.Files = append(obs.Files, f.Kind)
			}
			if err == nil {
				err = checkResult(test, dir, r)
			}
			obs.Passed = err == nil
			if err != nil {
				obs.Error = err.Error()
				t.Errorf("task failed: %v, receipts %+v", err, r.Calls)
			}
			results = append(results, obs)
		})
	}
	raw, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("LOCAL_MODEL %s\n", raw)
}

func checkResult(test exercise, dir string, r omnix.Result) error {
	for _, name := range test.tools {
		issued := 0
		for _, call := range r.Calls {
			if call.Tool == name && call.Error == "" && !call.Reused {
				issued++
			}
		}
		if issued != 1 {
			return fmt.Errorf("expected one successful execution for %s, got %d", name, issued)
		}
	}
	if test.name == "read" && !strings.Contains(r.Answer, "WILLOW-9231") {
		return errors.New("answer lacks file evidence")
	}
	if len(r.Artifacts) != len(test.kinds) {
		return errors.New("wrong number of files")
	}
	for i, f := range r.Artifacts {
		if f.Kind != test.kinds[i] {
			return errors.New("unexpected artifact type")
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Location))
		if err != nil {
			return err
		}
		switch f.Kind {
		case "document":
			if !strings.HasPrefix(string(b), "# Launch") || !bytes.Contains(b, []byte("Meet at noon.")) {
				return errors.New("missing memo text")
			}
		case "evidence":
			var e research.Evidence
			if err = json.Unmarshal(b, &e); err != nil || len(e.Sources) == 0 || e.Sources[0].Title != "google/adk-go" {
				return errors.New("wrong search result")
			}
		case "analysis":
			var a data.Report
			if err = json.Unmarshal(b, &a); err != nil || a.Matched != 100 || a.Query.Op != "count" || a.Query.Group != "license" || len(a.Groups) != 4 {
				return errors.New("unexpected aggregation")
			}
			for _, g := range a.Groups {
				if g.Value != map[string]float64{"MIT": 57, "Apache-2.0": 40, "AGPL-3.0": 2, "MPL-2.0": 1}[g.Label] {
					return errors.New("wrong license count")
				}
			}
		case "xlsx":
			book, err := data.Parse(bytes.NewReader(b), "xlsx")
			if err != nil || book.Len() != 4 {
				return errors.New("invalid exported table")
			}
			for _, row := range book.Page(0, 4) {
				if len(row) < 2 || row[1] != map[string]string{"MIT": "57", "Apache-2.0": "40", "AGPL-3.0": "2", "MPL-2.0": "1"}[row[0]] {
					return errors.New("wrong workbook data")
				}
			}
		case "pptx":
			z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
			if err != nil {
				return err
			}
			for i, texts := range [][]string{{"River Lab"}, {"Milestones", "Design", "Delivery"}} {
				part, err := z.Open(fmt.Sprintf("ppt/slides/slide%d.xml", i+1))
				if err != nil {
					return err
				}
				raw, err := io.ReadAll(part)
				_ = part.Close()
				if err != nil {
					return err
				}
				for _, text := range texts {
					if !bytes.Contains(raw, []byte(text)) {
						return errors.New("missing slide text")
					}
				}
			}
		}
	}
	return nil
}
