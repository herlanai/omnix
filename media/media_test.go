package media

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
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/avc"
)

type transport func(*http.Request) (*http.Response, error)

func (rt transport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }
func endpoint(fn func(*http.Request) (*http.Response, error)) *http.Client {
	return &http.Client{Transport: transport(fn)}
}
func response(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Header: make(http.Header)}, nil
}

func picture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 23, 18))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func payload(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if r.Header.Get("Authorization") != "Bearer test-key" || r.Method != "POST" || p["model"] != "endpoint" {
		t.Fatal("credentials, method or model")
	}
	return p
}

func TestImages(t *testing.T) {
	img := picture(t)
	for _, provider := range []string{"ark", "openai"} {
		t.Run(provider, func(t *testing.T) {
			c := Images{Provider: provider, APIKey: "test-key", Model: "endpoint"}
			c.Client = endpoint(func(r *http.Request) (*http.Response, error) {
				p := payload(t, r)
				if p["prompt"] != "lake" || !strings.HasSuffix(r.URL.Path, "/images/generations") {
					t.Fatal(p)
				}
				if provider == "ark" && (p["response_format"] != "b64_json" || p["size"] != "2K" || p["stream"] != false) {
					t.Fatal(p)
				}
				if provider == "openai" && (p["n"] != float64(1) || p["response_format"] != nil || p["size"] != "1024x1024") {
					t.Fatal(p)
				}
				return response(200, fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(img)))
			})
			got, err := c.Generate(t.Context(), ImageRequest{Prompt: "lake"})
			if err != nil || got.Width != 23 || got.Height != 18 || got.Format != "png" || !bytes.Equal(got.Bytes, img) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestAmbiguousSubmissionAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		code      int
		body      string
		uncertain bool
	}{
		{200, `{"data":[{"url":"https://example.org/secret"}]}`, true},
		{200, `{"data":[{"b64_json":"Q09SUlVQVA=="}]}`, true},
		{200, `{"data":[{"b64_json":"**"}]}`, true}, {200, "", true},
		{400, "secret", false}, {429, "secret", false}, {408, "secret", true}, {503, "secret", true}, {0, "secret", true},
	} {
		n := 0
		c := Images{Provider: "openai", APIKey: "test-key", Model: "endpoint", Client: endpoint(func(*http.Request) (*http.Response, error) {
			n++
			if tc.code == 0 {
				return nil, errors.New("secret")
			}
			return response(tc.code, tc.body)
		})}
		_, err := c.Generate(t.Context(), ImageRequest{Prompt: "lake"})
		if err == nil || errors.Is(err, omnix.ErrUncertain) != tc.uncertain || strings.Contains(err.Error(), "secret") || n != 1 {
			t.Fatal(tc, n, err)
		}
	}
}

func TestVideoLifecycle(t *testing.T) {
	ctx := t.Context()
	img := picture(t)
	clip, err := avc.Encode(ctx, 16, 16, 24, 2, func(int) *image.RGBA { return image.NewRGBA(image.Rect(0, 0, 16, 16)) })
	if err != nil {
		t.Fatal(err)
	}
	posts, gets, downloads := 0, 0, 0
	v := Video{APIKey: "test-key", Model: "endpoint", Interval: time.Microsecond}
	v.Client = endpoint(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "video.tos-cn-beijing.volces.com" {
			downloads++
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Query().Get("sign") != "private" || r.Method != "GET" {
				t.Error("invalid download")
			}
			return response(200, string(clip))
		}
		if r.Method == "POST" {
			posts++
			p := payload(t, r)
			content, _ := json.Marshal(p["content"])
			if !strings.HasSuffix(r.URL.Path, "/contents/generations/tasks") || p["generate_audio"] != false || p["duration"] != float64(5) || p["ratio"] != "adaptive" || !bytes.Contains(content, []byte(`"role":"first_frame"`)) || !bytes.Contains(content, []byte("data:image/png;base64,"+base64.StdEncoding.EncodeToString(img))) {
				t.Fatal(p)
			}
			return response(200, `{"id":"task-01"}`)
		}
		if !strings.HasSuffix(r.URL.Path, "/tasks/task-01") || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatal(r.URL.Path)
		}
		gets++
		switch gets {
		case 1:
			return response(200, `{"id":"task-01","status":"queued"}`)
		case 2:
			return response(200, `{"id":"task-01","status":"running"}`)
		default:
			return response(200, `{"id":"task-01","status":"succeeded","content":{"video_url":"https://video.tos-cn-beijing.volces.com/file.mp4?sign=private"}}`)
		}
	})
	initial, err := v.Start(ctx, VideoRequest{Prompt: "ripples", FirstFrame: img})
	if err != nil || initial.ID != "task-01" {
		t.Fatal(initial, err)
	}
	j, err := v.Wait(ctx, initial.ID)
	if err != nil || j.Status != "succeeded" {
		t.Fatal(err)
	}
	saved, _ := json.Marshal(j)
	if bytes.Contains(saved, []byte("private")) || bytes.Contains(saved, []byte("volces")) {
		t.Fatal("leaked URL")
	}
	raw, err := v.Download(ctx, j)
	if err != nil || !bytes.Equal(raw, clip) || posts != 1 || gets != 3 || downloads != 1 {
		t.Fatal(posts, gets, downloads, err)
	}
}

func TestVideoRejectsBadStateBeforeEffects(t *testing.T) {
	ctx := t.Context()
	v := Video{APIKey: "test-key", Model: "endpoint", Client: endpoint(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected HTTP call"); return nil, nil })}
	for _, q := range []VideoRequest{{}, {Prompt: "ok", Duration: 99}, {Prompt: "ok", Ratio: "strange"}, {Prompt: "ok", FirstFrame: picture(t), Ratio: "1:1"}, {Prompt: "ok", FirstFrame: []byte("text")}} {
		if _, err := v.Start(ctx, q); err == nil || errors.Is(err, omnix.ErrUncertain) {
			t.Fatal(q, err)
		}
	}
	if _, err := v.Get(ctx, "../task"); err == nil {
		t.Fatal("bad job id")
	}
	for _, url := range []string{"https://volces.com.example.org/file", "https://localhost:8443", "https://user:pass@video.volces.com", "http://video.volces.com", "https://untrusted.invalid/a.mp4"} {
		if _, err := v.Download(ctx, Job{ID: "valid", Status: "succeeded", VideoURL: url}); err == nil {
			t.Fatal(url)
		}
	}
	for _, raw := range []string{`{"id":"wrong","status":"running"}`, `{"id":"a","status":"succeeded"}`, `{"id":"a","status":"cancelled"}`, `{"id":"a","status":"expired"}`, `{"id":"a","status":"failed"}`, `{"id":"a","status":"unknown"}`} {
		v.Client = endpoint(func(*http.Request) (*http.Response, error) { return response(200, raw) })
		if _, err := v.Wait(ctx, "a"); err == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{"<html>oops</html>", "0000ftypbrokenpadding", string(make([]byte, 18))} {
		v.Client = endpoint(func(*http.Request) (*http.Response, error) { return response(200, raw) })
		if _, err := v.Download(ctx, Job{ID: "a", Status: "succeeded", VideoURL: "https://file.volces.com"}); err == nil {
			t.Fatal("accepted invalid movie")
		}
	}
	timed, cancel := context.WithCancel(ctx)
	v.Client = endpoint(func(*http.Request) (*http.Response, error) {
		cancel()
		return response(200, `{"id":"a","status":"queued"}`)
	})
	if _, err := v.Wait(timed, "a"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v.Client = endpoint(func(*http.Request) (*http.Response, error) { return response(200, `{"id":"../bad"}`) })
	if _, err := v.Start(ctx, VideoRequest{Prompt: "lake"}); !errors.Is(err, omnix.ErrUncertain) {
		t.Fatal(err)
	}
}
