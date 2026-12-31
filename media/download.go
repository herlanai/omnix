package media

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/herlanai/omnix/internal/netx"
)

// Download accepts only successful tasks and known Ark storage origins or
// host-approved CDN names. The signed URL receives no API authentication.
// The client must not attach credentials via custom transports or cookies.
func (v Video) Download(ctx context.Context, job Job) ([]byte, error) {
	u, err := url.Parse(job.VideoURL)
	if err != nil || job.Status != "succeeded" || !jobID.MatchString(job.ID) || u.Scheme != "https" ||
		u.User != nil || u.Port() != "" || u.Fragment != "" || u.Hostname() == "" {
		return nil, errors.New("media: invalid video result")
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".volces.com") && !strings.HasSuffix(host, ".bytepluses.com") && !slices.Contains(v.DownloadHosts, host) {
		return nil, errors.New("media: storage host outside approved list")
	}
	client := v.Client
	if client != nil {
		clone := *client
		clone.Jar = nil
		client = &clone
	}
	resp, err := netx.Open(ctx, client, "GET", job.VideoURL, http.Header{"Accept": {"video/mp4"}}, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const limit = 128 << 20
	if resp.ContentLength > limit {
		return nil, errors.New("media: video exceeds 128 MiB")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("media: incomplete video download")
	}
	if len(raw) > limit || !mp4Container(raw) {
		return nil, errors.New("media: expected a bounded MP4 file")
	}
	return raw, nil
}

// Validate top-level boxes and their lengths. Playback and semantic quality
// require a decoder. Never store an HTML error page as an MP4 artifact.
func mp4Container(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	var moov, mdat bool
	for len(b) > 0 {
		if len(b) < 8 {
			return false
		}
		n, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		if n == 1 {
			if len(b) < 16 {
				return false
			}
			head = 16
			n = binary.BigEndian.Uint64(b[8:])
		} else if n == 0 {
			n = uint64(len(b))
		}
		if n < head || n > uint64(len(b)) {
			return false
		}
		switch string(b[4:8]) {
		case "moov":
			moov = n > head
		case "mdat":
			mdat = n > head
		}
		b = b[n:]
	}
	return moov && mdat
}
