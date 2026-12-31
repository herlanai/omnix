package studio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/media"
)

func (s *Studio) generateImage(ctx context.Context, q media.ImageRequest) (omnix.Delivery, error) {
	result, err := s.cfg.Images.Generate(ctx, q)
	if err != nil {
		return omnix.Delivery{}, err
	}
	// Save the paid response even if cancellation arrived after generation.
	a, err := s.store.Put(context.WithoutCancel(ctx), "image", result.Format, "image/"+result.Format, result.Bytes)
	if err != nil {
		return omnix.Delivery{}, fmt.Errorf("%w: image generated but not saved: %w", omnix.ErrUncertain, err)
	}
	return deliver(a, map[string]int{"width": result.Width, "height": result.Height}), nil
}

type videoInput struct {
	Prompt     string `json:"prompt"`
	Duration   int    `json:"duration,omitempty" doc:"Duration in seconds, 4..15. Default 5."`
	Ratio      string `json:"ratio,omitempty" enum:"adaptive,16:9,9:16,1:1,3:4,4:3,21:9"`
	FirstFrame string `json:"first_frame,omitempty" doc:"Optional image artifact to upload as the first frame. Requires permission to share the image."`
}

func (s *Studio) startVideo(ctx context.Context, q videoInput) (omnix.Delivery, error) {
	input := media.VideoRequest{Prompt: q.Prompt, Duration: q.Duration, Ratio: q.Ratio}
	if q.FirstFrame != "" {
		if !s.cfg.UploadFrames {
			return omnix.Delivery{}, errors.New("image uploads are disabled")
		}
		img, err := s.store.Read(ctx, "image", q.FirstFrame, 24<<20)
		if err != nil {
			return omnix.Delivery{}, err
		}
		input.FirstFrame = img
	}
	job, err := s.cfg.Video.Start(ctx, input)
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.JSON(context.WithoutCancel(ctx), "video_job", job)
	if err != nil {
		return omnix.Delivery{}, fmt.Errorf("%w: save existing job %s manually: %w", omnix.ErrUncertain, job.ID, err)
	}
	return deliver(a, job), nil
}

type waitInput struct {
	Job     string `json:"job" doc:"Location of the video_job JSON file from start_video."`
	Seconds int    `json:"seconds,omitempty" doc:"Wait for up to 1..300 seconds. Default 90."`
}

func (s *Studio) waitVideo(ctx context.Context, q waitInput) (omnix.Delivery, error) {
	if q.Seconds == 0 {
		q.Seconds = 90
	}
	if q.Seconds < 1 || q.Seconds > 300 {
		return omnix.Delivery{}, errors.New("invalid wait time")
	}
	job, err := readJSON[media.Job](ctx, s, "video_job", q.Job)
	if err != nil {
		return omnix.Delivery{}, err
	}
	wait, stop := context.WithTimeout(ctx, time.Duration(q.Seconds)*time.Second)
	defer stop()
	current, err := s.cfg.Video.Wait(wait, job.ID)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return omnix.Delivery{}, fmt.Errorf("job still pending, call wait_video with %s again", q.Job)
		}
		return omnix.Delivery{}, err
	}
	raw, err := s.cfg.Video.Download(ctx, current)
	if err != nil {
		return omnix.Delivery{}, err
	}
	a, err := s.store.Put(ctx, "video", "mp4", "video/mp4", raw)
	if err != nil {
		return omnix.Delivery{}, err
	}
	return deliver(a, current), nil
}
