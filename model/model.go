// Package model adapts chat providers to the OmniX model interface.
package model

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/internal/netx"
)

const maxResponse = 16 << 20

// Config is shared by the chat adapters. BaseURL is an API prefix such as
// https://api.openai.com/v1, not an individual method. APIKey is optional for
// a local OpenAI-compatible endpoint. JSON switches off streaming.
type Config struct {
	Model   string
	APIKey  string
	BaseURL string
	Client  *http.Client
	JSON    bool
}

type provider struct {
	cfg  Config
	kind string
}

func OpenAI(c Config) omnix.Model {
	if c.BaseURL == "" {
		c.BaseURL = "https://api.openai.com/v1"
	}
	return &provider{c, "openai"}
}

// Responses uses the OpenAI Responses API with client-managed history.
// The provider receives store=false. Local checkpoints retain output items.
func Responses(c Config) omnix.Model {
	if c.BaseURL == "" {
		c.BaseURL = "https://api.openai.com/v1"
	}
	return &provider{c, "responses"}
}

func DeepSeek(c Config) omnix.Model {
	if c.BaseURL == "" {
		c.BaseURL = "https://api.deepseek.com"
	}
	return &provider{c, "deepseek"}
}

func Anthropic(c Config) omnix.Model {
	if c.BaseURL == "" {
		c.BaseURL = "https://api.anthropic.com/v1"
	}
	return &provider{c, "anthropic"}
}

func (p *provider) Complete(ctx context.Context, r omnix.Request) (omnix.Reply, error) {
	if r.Model == "" {
		r.Model = p.cfg.Model
	}
	if strings.TrimSpace(r.Model) == "" {
		return omnix.Reply{}, errors.New("model: set a model identifier")
	}
	if p.kind == "responses" {
		return p.respond(ctx, r)
	}
	if p.kind == "anthropic" {
		return p.messages(ctx, r)
	}
	return p.chat(ctx, r)
}

func (p *provider) post(ctx context.Context, path string, h http.Header, body any) (io.ReadCloser, error) {
	if !p.cfg.JSON {
		h.Set("Accept", "text/event-stream")
	}
	r, err := netx.Open(ctx, p.cfg.Client, http.MethodPost, strings.TrimRight(p.cfg.BaseURL, "/")+path, h, body)
	if err != nil {
		var status *netx.StatusError
		if errors.As(err, &status) {
			switch {
			case status.Overflow:
				return nil, fmt.Errorf("%w: %v", omnix.ErrContextFull, err)
			case status.Code == 408 || status.Code == 429 || status.Code >= 500:
				return nil, fmt.Errorf("%w: %v", omnix.ErrTransient, err)
			}
		}
		return nil, err
	}
	return r.Body, nil
}

// events reads standard SSE records. A response is valid only after its
// protocol-specific terminal event. A clean TCP close does not commit calls.
func events(ctx context.Context, src io.Reader, consume func(string) (bool, error)) error {
	limited := &io.LimitedReader{R: src, N: maxResponse + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 8192), maxResponse)
	var data []string
	flush := func() (bool, error) {
		if len(data) == 0 {
			return false, nil
		}
		msg := strings.Join(data, "\n")
		data = data[:0]
		return consume(msg)
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if limited.N <= 0 {
			return errors.New("model: stream too large")
		}
		line := scanner.Text()
		if !utf8.ValidString(line) {
			return errors.New("model: invalid UTF-8")
		}
		if line == "" {
			end, err := flush()
			if end || err != nil {
				return err
			}
		} else if d, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(d, " "))
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("model: stream: %w", err)
	}
	if end, err := flush(); end || err != nil {
		return err
	}
	return fmt.Errorf("model: missing stream terminator: %w", io.ErrUnexpectedEOF)
}

func validate(reply omnix.Reply, reason string) (omnix.Reply, error) {
	switch reason {
	case "stop", "end_turn", "stop_sequence":
		if len(reply.Calls) > 0 {
			return omnix.Reply{Usage: reply.Usage}, errors.New("model: unexpected tool batch at stop")
		}
	case "tool_calls", "tool_use":
		if len(reply.Calls) == 0 {
			return omnix.Reply{Usage: reply.Usage}, errors.New("model: missing tool batch")
		}
	default:
		return omnix.Reply{Usage: reply.Usage}, errors.New("model: incomplete or refused reply")
	}
	if len(reply.Calls) == 0 && strings.TrimSpace(reply.Text) == "" {
		return omnix.Reply{Usage: reply.Usage}, errors.New("model: empty reply")
	}
	return reply, nil
}
