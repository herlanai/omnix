// Package media provides text-to-image and asynchronous text/image-to-video
// clients. Submission and polling are separate so callers can save job IDs.
// Model names, credentials and destination services are supplied by the host.
package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
)

const ark = "https://ark.cn-beijing.volces.com/api/v3"

// Images supports Ark Seedream and the OpenAI GPT Image JSON protocol.
// Responses must contain decodable base64 image bytes, never remote URLs.
type Images struct {
	Provider string // "ark" or "openai"
	APIKey   string
	Model    string
	BaseURL  string
	Client   *http.Client
}

type ImageRequest struct {
	Prompt string `json:"prompt" doc:"Describe the subject, composition, style and any exact text."`
	Size   string `json:"size,omitempty" doc:"Leave empty for the provider default selected by the host."`
}

type Image struct {
	Bytes         []byte
	Format        string
	Width, Height int
}

func parseImage(raw []byte) (Image, error) {
	var empty Image
	if len(raw) == 0 || len(raw) > 24<<20 {
		return empty, errors.New("media: empty or oversized image")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 20_000_000 {
		return empty, errors.New("media: invalid image dimensions or encoding")
	}
	if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
		return empty, errors.New("media: corrupt image")
	}
	return Image{Bytes: raw, Format: format, Width: cfg.Width, Height: cfg.Height}, nil
}

func configured(key, model, prompt string) error {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(model) == "" {
		return errors.New("media: key and model are required")
	}
	if strings.TrimSpace(prompt) == "" || utf8.RuneCountInString(prompt) > 8000 {
		return errors.New("media: expected a prompt of 1..8000 characters")
	}
	return nil
}

// A transport failure after sending a paid submission is ambiguous. The
// caller must inspect provider history before deciding whether to resubmit.
func submission(err error) error {
	var status *netx.StatusError
	if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 && status.Code != 408 {
		return err
	}
	return fmt.Errorf("%w: check provider activity before resubmitting: %w", omnix.ErrUncertain, err)
}

func (c Images) Generate(ctx context.Context, q ImageRequest) (Image, error) {
	var empty Image
	if err := configured(c.APIKey, c.Model, q.Prompt); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	base := strings.TrimRight(c.BaseURL, "/")
	payload := map[string]any{"model": c.Model, "prompt": q.Prompt}
	switch c.Provider {
	case "ark":
		if base == "" {
			base = ark
		}
		payload["response_format"] = "b64_json"
		payload["output_format"] = "png"
		payload["stream"] = false
		if q.Size == "" {
			q.Size = "2K"
		}
	case "openai":
		if base == "" {
			base = "https://api.openai.com/v1"
		}
		payload["n"] = 1
		if q.Size == "" {
			q.Size = "1024x1024"
		}
	default:
		return empty, errors.New("media: select ark or openai image provider")
	}
	if len(q.Size) > 40 {
		return empty, errors.New("media: invalid size")
	}
	payload["size"] = q.Size
	var result struct {
		Data []struct {
			Encoded string `json:"b64_json"`
		} `json:"data"`
	}
	if err := netx.JSON(ctx, c.Client, http.MethodPost, base+"/images/generations", netx.Bearer(c.APIKey), payload, 34<<20, &result); err != nil {
		return empty, submission(err)
	}
	if len(result.Data) != 1 || result.Data[0].Encoded == "" {
		return empty, submission(errors.New("media: expected one base64 image"))
	}
	raw, err := base64.StdEncoding.DecodeString(result.Data[0].Encoded)
	if err != nil {
		return empty, submission(errors.New("media: invalid base64 image"))
	}
	img, err := parseImage(raw)
	if err != nil {
		return empty, submission(err)
	}
	return img, nil
}

// Video uses the Ark Seedance v3 task API. It never retries a submission.
type Video struct {
	APIKey   string
	Model    string
	BaseURL  string
	Client   *http.Client
	Interval time.Duration
	// Additional exact host names from which the application accepts video files.
	DownloadHosts []string
}

type VideoRequest struct {
	Prompt     string
	Duration   int
	Ratio      string
	FirstFrame []byte
}

// Job is safe to persist without a URL. A successful VideoURL is a temporary
// signed location and should be kept out of prompts and checkpoints.
type Job struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	VideoURL string `json:"-"`
}

var jobID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func (v Video) endpoint() string {
	base := strings.TrimRight(v.BaseURL, "/")
	if base == "" {
		base = ark
	}
	return base + "/contents/generations/tasks"
}

func (v Video) Start(ctx context.Context, r VideoRequest) (Job, error) {
	if err := configured(v.APIKey, v.Model, r.Prompt); err != nil {
		return Job{}, err
	}
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	if r.Duration == 0 {
		r.Duration = 5
	}
	if r.Duration < 4 || r.Duration > 15 {
		return Job{}, errors.New("media: duration must be 4..15 seconds")
	}
	if r.Ratio == "" {
		r.Ratio = "adaptive"
	}
	if !slices.Contains([]string{"adaptive", "16:9", "9:16", "1:1", "3:4", "4:3", "21:9"}, r.Ratio) {
		return Job{}, errors.New("media: invalid aspect ratio")
	}
	content := []map[string]any{{"type": "text", "text": r.Prompt}}
	if len(r.FirstFrame) > 0 {
		if r.Ratio != "adaptive" {
			return Job{}, errors.New("media: first frame needs adaptive aspect ratio")
		}
		img, err := parseImage(r.FirstFrame)
		if err != nil {
			return Job{}, err
		}
		data := "data:image/" + img.Format + ";base64," + base64.StdEncoding.EncodeToString(img.Bytes)
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": data}, "role": "first_frame"})
	}
	payload := map[string]any{"model": v.Model, "content": content, "duration": r.Duration, "ratio": r.Ratio, "generate_audio": false}
	var out struct {
		ID string `json:"id"`
	}
	if err := netx.JSON(ctx, v.Client, "POST", v.endpoint(), netx.Bearer(v.APIKey), payload, 1<<20, &out); err != nil {
		return Job{}, submission(err)
	}
	if !jobID.MatchString(out.ID) {
		return Job{}, submission(errors.New("media: no valid job ID"))
	}
	return Job{ID: out.ID, Status: "submitted"}, nil
}

// Get queries an existing job without creating a new one.
func (v Video) Get(ctx context.Context, id string) (Job, error) {
	if !jobID.MatchString(id) || strings.TrimSpace(v.APIKey) == "" {
		return Job{}, errors.New("media: invalid job ID or key")
	}
	var out struct {
		ID      string `json:"id"`
		Status  string `json:"status"`
		Content struct {
			URL string `json:"video_url"`
		} `json:"content"`
	}
	if err := netx.JSON(ctx, v.Client, "GET", v.endpoint()+"/"+id, netx.Bearer(v.APIKey), nil, 1<<20, &out); err != nil {
		return Job{}, err
	}
	if out.ID != id {
		return Job{}, errors.New("media: job ID mismatch")
	}
	job := Job{ID: id, Status: out.Status}
	switch out.Status {
	case "running", "queued":
		return job, nil
	case "failed", "cancelled", "expired":
		return job, fmt.Errorf("media: video job %s %s", id, out.Status)
	case "succeeded":
		u, err := url.Parse(out.Content.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
			return job, errors.New("media: missing or invalid video location")
		}
		job.VideoURL = out.Content.URL
		return job, nil
	default:
		return Job{}, errors.New("media: unknown job state")
	}
}

// Wait polls until completion or cancellation. Canceling the wait does not
// cancel the provider's work. Persist id and call Wait again to reconnect.
func (v Video) Wait(ctx context.Context, id string) (Job, error) {
	interval := v.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		if err := ctx.Err(); err != nil {
			return Job{ID: id}, err
		}
		job, err := v.Get(ctx, id)
		if err != nil || job.Status == "succeeded" {
			return job, err
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(interval):
		}
	}
}
