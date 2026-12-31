package studio_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	x "github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/avc"
	"github.com/herlanai/omnix/media"
	"github.com/herlanai/omnix/studio"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(body string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}
func call(id, name, args string) x.Call {
	return x.Call{ID: id, Name: name, Input: json.RawMessage(args)}
}
func ref(t *testing.T, r x.Request, id string) string {
	t.Helper()
	for _, m := range r.Messages {
		if m.CallID == id {
			var data x.Delivery
			if m.Failed || json.Unmarshal([]byte(m.Text), &data) != nil || len(data.Artifacts) != 1 {
				t.Fatal(id, m.Text)
			}
			return data.Artifacts[0].Location
		}
	}
	t.Fatalf("missing call %s", id)
	return ""
}

func TestMediaAgent(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	var frame bytes.Buffer
	if err := png.Encode(&frame, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	movie, err := avc.Encode(ctx, 16, 16, 24, 2, func(int) *image.RGBA { return image.NewRGBA(image.Rect(0, 0, 16, 16)) })
	if err != nil {
		t.Fatal(err)
	}
	var images, jobs, polls, downloads int
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/images/generations"):
			images++
			return reply(fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(frame.Bytes())))
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/tasks"):
			jobs++
			b, _ := io.ReadAll(r.Body)
			if !bytes.Contains(b, []byte("data:image/png;base64,")) || !bytes.Contains(b, []byte("first_frame")) {
				t.Error("missing first frame")
			}
			return reply(`{"id":"job01"}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/tasks/job01"):
			polls++
			return reply(`{"id":"job01","status":"succeeded","content":{"video_url":"https://tos.volces.com/movie?sig=private"}}`)
		case r.URL.Host == "tos.volces.com":
			downloads++
			return reply(string(movie))
		default:
			t.Fatalf("unexpected route %s", r.URL.Path)
			return nil, nil
		}
	})}
	cfg := studio.Config{Dir: root, Images: &media.Images{APIKey: "test", Model: "image", Provider: "ark", Client: client}, Video: &media.Video{APIKey: "test", Model: "video", Client: client}, UploadFrames: true}
	s, err := studio.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	step := 0
	model := x.ModelFunc(func(_ context.Context, req x.Request) (x.Reply, error) {
		step++
		switch step {
		case 1:
			return x.Reply{Calls: []x.Call{call("img", "generate_image", `{"prompt":"leaves"}`), call("extra", "generate_image", `{"prompt":"another"}`)}}, nil
		case 2:
			return x.Reply{Calls: []x.Call{call("job", "start_video", fmt.Sprintf(`{"prompt":"wind","first_frame":%q}`, ref(t, req, "img")))}}, nil
		case 3:
			return x.Reply{Text: "Video generated."}, nil
		case 4:
			if !strings.Contains(req.Messages[len(req.Messages)-1].Text, "missing video") {
				t.Fatal("job counted as a video")
			}
			return x.Reply{Calls: []x.Call{call("video", "wait_video", fmt.Sprintf(`{"job":%q}`, ref(t, req, "job")))}}, nil
		default:
			if strings.Contains(req.Messages[len(req.Messages)-1].Text, "sig=") {
				t.Fatal("leaked signed URL")
			}
			return x.Reply{Text: "complete"}, nil
		}
	})
	session := filepath.Join(t.TempDir(), "checkpoint.json")
	a, err := s.Agent(x.Config{Model: model, Store: x.FileStore(session)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.Do(ctx, x.Task{Prompt: "clip", Deliver: []string{"image", "video"}})
	if err != nil || r.Repairs != 1 || len(r.Artifacts) != 3 || len(r.Calls) != 4 || images != 1 || jobs != 1 || polls != 1 || downloads != 1 || r.Calls[1].Error == "" {
		t.Fatal(r, err, images, jobs, polls, downloads)
	}
	b, err := os.ReadFile(session)
	if err != nil || bytes.Contains(b, []byte("sig=private")) || bytes.Contains(b, []byte("data:image")) {
		t.Fatal("checkpoint leak", err)
	}
	for _, f := range r.Artifacts {
		path := filepath.Join(root, f.Location)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if f.Kind == "video" && !bytes.Equal(b, movie) {
			t.Fatal("video altered")
		}
		if f.Kind == "video_job" && !bytes.Contains(b, []byte("job01")) {
			t.Fatal("job not saved")
		}
	}
	cfg.UploadFrames = false
	restricted, err := studio.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restricted.Close()
	for _, tool := range restricted.Tools() {
		if tool.Spec().Name == "start_video" {
			_, err = tool.Invoke(ctx, json.RawMessage(fmt.Sprintf(`{"prompt":"wind","first_frame":%q}`, r.Artifacts[0].Location)))
			if err == nil || jobs != 1 {
				t.Fatal("frame uploaded without consent")
			}
		}
	}
	if err = os.WriteFile(filepath.Join(root, r.Artifacts[0].Location), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.Verify(ctx, r); err == nil {
		t.Fatal("accepted tampered file")
	}
}

func TestUnknownSubmissionSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	attempts := 0
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { attempts++; return nil, errors.New("connection lost") })}
	s, err := studio.Open(studio.Config{Dir: t.TempDir(), Video: &media.Video{APIKey: "test", Model: "id", Client: client}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := x.Config{Store: x.FileStore(filepath.Join(t.TempDir(), "state.json")), Model: x.ModelFunc(func(_ context.Context, r x.Request) (x.Reply, error) {
		if len(r.Messages) == 1 {
			return x.Reply{Calls: []x.Call{call("paid", "start_video", `{"prompt":"city"}`)}}, nil
		}
		return x.Reply{Text: "already checked"}, nil
	})}
	a, err := s.Agent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Run(ctx, "clip"); !errors.Is(err, x.ErrUncertain) {
		t.Fatal(err)
	}
	b, err := s.Agent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	status, err := b.Status(ctx)
	if err != nil || len(status.InFlight) != 1 || status.InFlight[0].ID != "paid" {
		t.Fatal(status, err)
	}
	if _, err = b.Resume(ctx); !errors.Is(err, x.ErrUncertain) {
		t.Fatal(err)
	}
	if err = b.Reconcile(ctx, []x.Resolution{{ID: "paid", Error: "verified rejected"}}); err != nil {
		t.Fatal(err)
	}
	r, err := b.Resume(ctx)
	if err != nil || r.Answer != "already checked" || attempts != 1 || r.Calls[0].Error != "verified rejected" {
		t.Fatal(r, err, attempts)
	}
}

func TestNoImplicitAccess(t *testing.T) {
	s, err := studio.Open(studio.Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []string
	for _, tool := range s.Tools() {
		got = append(got, tool.Spec().Name)
	}
	if !slices.Equal(got, []string{"current_time", "make_deck", "write_document", "merge_evidence", "read_source", "write_report"}) {
		t.Fatal(got)
	}
}
