// Package netx implements bounded HTTP exchanges with host-selected endpoints.
package netx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// StatusError deliberately omits the response text. Services sometimes
// echo credentials, request contents or sensitive signed URLs in errors.
type StatusError struct {
	Code     int
	Overflow bool
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("provider: HTTP %d %s", e.Code, http.StatusText(e.Code))
}

// Endpoint allows TLS endpoints and local development services.
func Endpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil, errors.New("provider: invalid endpoint")
	}
	local := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("provider: HTTPS or loopback required")
	}
	return u, nil
}

// Open never redirects requests carrying credentials or prompt contents.
// Endpoints are configuration, never model arguments.
func Open(ctx context.Context, client *http.Client, method, endpoint string, headers http.Header, payload any) (*http.Response, error) {
	u, err := Endpoint(endpoint)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("provider: encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errors.New("provider: invalid request")
	}
	for k, v := range headers {
		req.Header[k] = v
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("User-Agent", "OmniX/2 (+https://github.com/herlanai/omnix)")
	var hc http.Client
	if client != nil {
		hc = *client
	} else {
		hc.Timeout = 5 * time.Minute
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if e, ok := err.(*url.Error); ok && e.Timeout() {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("provider: HTTP transport failed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		text := strings.ToLower(string(detail))
		overflow := (resp.StatusCode == 400 || resp.StatusCode == 422) &&
			(strings.Contains(text, "context_length_exceeded") || strings.Contains(text, "maximum context length") ||
				strings.Contains(text, "prompt is too long") || strings.Contains(text, "context window exceeded"))
		return nil, &StatusError{Code: resp.StatusCode, Overflow: overflow}
	}
	return resp, nil
}

func Bearer(key string) http.Header {
	h := make(http.Header)
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

func Decode(r io.Reader, maxBytes int64, target any) error {
	b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return fmt.Errorf("provider: reading response: %w", err)
	}
	if int64(len(b)) > maxBytes {
		return fmt.Errorf("provider: response exceeds %d bytes", maxBytes)
	}
	if err := json.Unmarshal(b, target); err != nil {
		return errors.New("provider: malformed JSON response")
	}
	return nil
}

func JSON(ctx context.Context, client *http.Client, method, endpoint string, headers http.Header, payload any, maxBytes int64, target any) error {
	resp, err := Open(ctx, client, method, endpoint, headers, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return Decode(resp.Body, maxBytes, target)
}
