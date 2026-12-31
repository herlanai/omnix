package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/herlanai/omnix/pkg/model3d"
)

// Decode the public wire format independently of the handler. In particular,
// the preview must be valid base64 and the editable spec must be a JSON object.
type modelWireEvent struct {
	Type, Text string
	Tool       traceEntry
	Requests   int
	Artifact   *struct {
		Spec    map[string]any
		Preview []byte
		Report  model3d.Report
	}
}

func modelChatEvents(t *testing.T, h http.Handler, mode, prompt string) []modelWireEvent {
	t.Helper()
	text, _ := json.Marshal(prompt)
	body := fmt.Sprintf(`{"mode":%q,"model3d":true,"messages":[{"role":"user","content":%s}]}`, mode, text)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(body)))
	if w.Code != 200 || !w.Flushed || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("unexpected 3D stream status %d", w.Code)
	}
	var events []modelWireEvent
	for line := range strings.Lines(w.Body.String()) {
		if n := len(events); n > 0 && (events[n-1].Type == "done" || events[n-1].Type == "error") {
			t.Fatal("unexpected event after terminal 3D response")
		}
		var e modelWireEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Type == "" ||
			strings.Contains(line, "fake-secret") || strings.Contains(line, "private-reasoning") {
			t.Fatalf("invalid or unredacted event %d: %v", len(events), err)
		}
		if (e.Type == "done") != (e.Artifact != nil) || e.Artifact != nil && (e.Artifact.Spec == nil || len(e.Artifact.Preview) == 0) {
			t.Fatalf("unexpected artifact state on %s", e.Type)
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		t.Fatal("empty 3D stream")
	}
	return events
}

const (
	boxSpec3D = `{"parts":[{"kind":"box","size":[8,6,4],"color":"#aa4411"}]}`
	badSpec3D = `{"parts":[{"kind":"tube","radius":4,"tube":5,"height":7}]}`
)

func TestModelOfflineAndExportAfterFailure(t *testing.T) {
	s := testChatService(t, nil)
	events := modelChatEvents(t, s, "offline", boxSpec3D)
	if len(events) != 3 || events[0].Type != "tool" || events[0].Tool.Tool != model3d.ToolName ||
		events[0].Tool.Failed || events[1].Type != "text" || events[2].Type != "done" || events[2].Requests != 0 {
		t.Fatal("expected a local build, inspection note and completed model")
	}
	a := events[2].Artifact
	var trace model3d.Report
	if json.Unmarshal([]byte(events[0].Tool.Output), &trace) != nil || a.Report != trace ||
		!trace.Closed || trace.Triangles != 12 || trace.SizeMM != (model3d.Vec3{X: 8, Y: 6, Z: 4}) || trace.VolumeMM3 != 192 {
		t.Fatalf("incorrect artifact report %+v", a.Report)
	}
	img, err := png.Decode(bytes.NewReader(a.Preview))
	if err != nil || img.Bounds().Dx() != 800 || img.Bounds().Dy() != 800 {
		t.Fatalf("invalid model preview: %v", err)
	}
	for _, invalid := range []string{badSpec3D, "make a cube", `{"parts":[]}`, `{"path":"elsewhere","parts":[{"kind":"sphere","radius":3}]}`} {
		failed := modelChatEvents(t, s, "offline", invalid)
		if len(failed) != 1 || failed[0].Type != "error" || failed[0].Text == "" {
			t.Fatalf("invalid specification accepted: %s", invalid)
		}
	}

	// The first response must still suffice to export that exact revision.
	for format, mime := range map[string]string{"obj": "model/obj", "glb": "model/gltf-binary", "stl": "model/stl"} {
		raw, _ := json.Marshal(map[string]any{"format": format, "spec": a.Spec})
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/model/export", bytes.NewReader(raw)))
		if w.Code != 200 || w.Header().Get("Content-Type") != mime || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Disposition") != `attachment; filename="model.`+format+`"` {
			t.Fatalf("unexpected %s export response %d %v", format, w.Code, w.Header())
		}
		data := w.Body.Bytes()
		switch format {
		case "obj":
			if bytes.Count(data, []byte("\nf ")) != 12 || !bytes.Contains(data, []byte("v -4 2 -3\n")) {
				t.Error("wrong OBJ dimensions or triangle count")
			}
		case "glb":
			if len(data) < 12 || string(data[:4]) != "glTF" || binary.LittleEndian.Uint32(data[4:]) != 2 ||
				int(binary.LittleEndian.Uint32(data[8:])) != len(data) {
				t.Error("bad GLB header")
			}
		case "stl":
			if len(data) != 84+50*12 || binary.LittleEndian.Uint32(data[80:]) != 12 {
				t.Error("wrong binary STL triangle count")
			}
		}
	}
}

func TestModelEndpointsValidateRequests(t *testing.T) {
	s := testChatService(t, nil)
	const req = `{"mode":"offline","model3d":true,"messages":[{"role":"user","content":"复古火箭"}]}`
	for _, extra := range []string{`"knowledge":"local",`, `"computer":{},`} {
		chatPost(t, s, "/api/chat", "{"+extra+req[1:], 400)
	}
	chatPost(t, s, "/api/eval", req, 400)
	for _, bad := range []string{
		`{"format":"exe","spec":` + boxSpec3D + `}`,
		`{"format":"glb","spec":` + badSpec3D + `}`,
		`{"format":"obj","spec":` + boxSpec3D + `,"path":"elsewhere"}`,
		`{"format":"obj","spec":` + boxSpec3D + `}{}`,
	} {
		chatPost(t, s, "/api/model/export", bad, 400)
	}
	chatPost(t, s, "/api/model/preview?example=rocket", "", 405)
	for path, status := range map[string]int{
		"/api/model/export":                  405,
		"/api/model/preview?example=missing": 404,
		"/api/model/preview?example=rocket":  200,
		"/api/model/preview?example=flange":  200,
	} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d", path, w.Code, status)
		}
		if status == 200 {
			cfg, err := png.DecodeConfig(w.Body)
			if err != nil || cfg.Width != 480 || cfg.Height != 480 || w.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("invalid gallery image for %s: %v", path, err)
			}
		}
	}
}

func TestModelLiveRequiresSuccessfulLastBuild(t *testing.T) {
	// The real adapter parses SSE and the real pipeline runs the modeling
	// tool. Only the HTTP transport is scripted, with no external connection.
	const draft, accepted = "未经验证的草稿", "已生成长方体"
	for _, tc := range []struct {
		name    string
		replies []string
	}{
		{"unverified", []string{draft, draft}},
		{"repair", []string{draft, boxSpec3D, accepted}},
		{"stale", []string{boxSpec3D, badSpec3D, draft, draft}},
		{"corrected", []string{badSpec3D, boxSpec3D, accepted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			s := testChatService(t, func(r *http.Request) (*http.Response, error) {
				var req struct {
					Messages []chatMessage
					Tools    []struct{ Function struct{ Name string } }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Tools) != 1 ||
					req.Tools[0].Function.Name != model3d.ToolName || len(req.Messages) == 0 || requests >= len(tc.replies) {
					t.Errorf("invalid model request %d", requests)
					return chatResponse(400, ""), nil
				}
				if requests > 0 && tc.replies[requests-1] == boxSpec3D {
					last := req.Messages[len(req.Messages)-1]
					var report model3d.Report
					if last.Role != "tool" || json.Unmarshal([]byte(last.Content), &report) != nil || report.VolumeMM3 != 192 ||
						!report.Closed || len(last.Content) > 1024 {
						t.Error("expected only a compact report from a real build")
					}
				}
				next := tc.replies[requests]
				requests++
				if strings.HasPrefix(next, "{") {
					call := fmt.Sprintf(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"build%d","function":{"name":"create_3d_model","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, requests, next)
					return chatResponse(200, call+"\n"+chatUsage), nil
				}
				return chatResponse(200, `data: {"choices":[{"delta":{"reasoning_content":"private-reasoning","content":"`+next+`"},"finish_reason":"stop"}]}`+"\n"+chatUsage), nil
			})
			if err := os.WriteFile(s.op.config, []byte(`{"app_key":"fake-secret"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			events := modelChatEvents(t, s, "live", "生成一个长方体")
			last := events[len(events)-1]
			if requests != len(tc.replies) {
				t.Fatalf("expected %d requests, got %d (%s)", len(tc.replies), requests, last.Text)
			}
			for _, e := range events {
				if strings.Contains(e.Text, draft) {
					t.Fatal("unverified draft leaked")
				}
			}
			if tc.replies[len(tc.replies)-1] == accepted {
				if last.Type != "done" || last.Requests != requests || last.Artifact.Report.VolumeMM3 != 192 ||
					len(events) < 3 || events[len(events)-2].Text != accepted {
					t.Fatalf("successful build was not published: %s", last.Text)
				}
			} else if last.Type != "error" {
				t.Fatalf("published an unverified or stale model: %s", last.Type)
			}
		})
	}
}
