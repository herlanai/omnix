package studio

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/herlanai/omnix"
)

// Advertise only useful file inputs. This changes hints to the model, never
// the granted permissions or the actual validator. A path in a message is
// not evidence of delivery. Every read still goes through the artifact store.
type guided struct {
	next   omnix.Model
	custom map[string]bool
}

var refPattern = regexp.MustCompile(`\b(analysis|image|evidence|video_job)-[a-f0-9]{24}\.[a-z0-9]{1,8}\b`)

func (g guided) Complete(ctx context.Context, r omnix.Request) (omnix.Reply, error) {
	if len(r.Tools) == 0 {
		return g.next.Complete(ctx, r)
	}
	known := map[string]bool{}
	var receipts, analyses []string
	remember := func(kind, file string) {
		known[kind] = true
		if kind == "analysis" && !slices.Contains(analyses, file) && len(analyses) < 48 {
			analyses = append(analyses, file)
		}
	}
	for _, f := range r.Artifacts {
		if match := refPattern.FindStringSubmatch(f.Location); match != nil && match[0] == f.Location && match[1] == f.Kind {
			remember(f.Kind, f.Location)
			receipts = append(receipts, f.Location)
		}
	}
	// Users can supply saved files explicitly, including in previous turns.
	// Do not promote text from the user or an untrusted tool into the system prompt.
	for _, m := range r.Messages {
		if m.Role == "user" || (m.Role == "tool" && !m.Failed) {
			for _, ref := range refPattern.FindAllStringSubmatch(m.Text, 16) {
				remember(ref[1], ref[0])
			}
		}
	}
	if len(receipts) > 0 {
		r.System += "\nAvailable files from this task (copy the exact name): " + strings.Join(receipts, ", ")
	}
	tools := r.Tools[:0]
	for _, spec := range r.Tools {
		if !g.custom[spec.Name] {
			switch spec.Name {
			case "export_workbook", "chart_image", "chart_video", "read_analysis":
				if !r.MustCall && !known["analysis"] {
					continue
				}
				if len(analyses) > 0 {
					spec.Parameters = analysisParameters(spec.Parameters, analyses)
				}
			case "read_source", "merge_evidence", "write_report":
				if !r.MustCall && !known["evidence"] {
					continue
				}
			case "wait_video":
				if !r.MustCall && !known["video_job"] {
					continue
				}
			case "make_deck":
				spec.Parameters = deckParameters(spec.Parameters, known)
			}
		}
		tools = append(tools, spec)
	}
	r.Tools = tools
	return g.next.Complete(ctx, r)
}

// Uses a copy of the generated schema. Keep the exact field descriptions
// and types used by Define. The removed properties are all optional.
func deckParameters(raw json.RawMessage, known map[string]bool) json.RawMessage {
	type object = map[string]any
	var schema object
	if json.Unmarshal(raw, &schema) != nil {
		return raw
	}
	root, _ := schema["properties"].(object)
	slides, _ := root["slides"].(object)
	item, _ := slides["items"].(object)
	fields, _ := item["properties"].(object)
	if fields == nil {
		return raw
	}
	if !known["analysis"] {
		delete(fields, "analysis")
	}
	if !known["image"] {
		delete(fields, "image")
	}
	if !known["evidence"] {
		delete(fields, "sources")
		delete(root, "evidence")
	}
	b, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return b
}

// Give structured decoders a closed set of filenames already in context.
// This never looks at the directory or fills in missing model arguments.
func analysisParameters(raw json.RawMessage, files []string) json.RawMessage {
	type object = map[string]any
	var schema object
	if json.Unmarshal(raw, &schema) != nil {
		return raw
	}
	fields, _ := schema["properties"].(object)
	ref, _ := fields["analysis"].(object)
	if ref == nil {
		return raw
	}
	ref["enum"] = files
	ref["description"] = "Exact analysis JSON filename"
	b, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return b
}
