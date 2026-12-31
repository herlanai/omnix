// Package computeruse connects the OmniX computer_use tool to a bounded,
// explicitly selected surface. Create a separate Session for each agent run.
package computeruse

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/tools"
)

// Element describes a visible control. X and Y are its center in viewport pixels.
type Element struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Focused bool   `json:"focused,omitempty"`
}

// Frame is an observation after a single action. JPEG stays out of tool logs.
// Drivers may return only text and controls for non-visual surfaces.
type Frame struct {
	JPEG     []byte    `json:"-"`
	Text     string    `json:"text"`
	Elements []Element `json:"elements,omitempty"`
}

// Driver owns one viewport. Perform must honor cancellation and return a
// fresh frame at the same scale as Size. Implementations own target isolation.
type Driver interface {
	Size() (width, height int)
	Perform(context.Context, tools.ComputerAction) (Frame, error)
	Close() error
}

// Options controls one session. Callbacks run serially and must not call
// back into the session. Authorize must respect cancellation.
type Options struct {
	// MaxActions counts driver attempts including observations. Zero defaults to 16.
	MaxActions int
	// Authorize runs before every action, including screenshots. An error denies
	// the action. Mandatory for the native desktop, optional for custom drivers.
	Authorize func(context.Context, tools.ComputerAction) error
	// OnFrame receives a local copy of each successful observation.
	OnFrame func(tools.ComputerAction, Frame)
}

// Permissions reports native availability without requesting macOS access.
type Permissions struct {
	Supported, ScreenRecording, Accessibility bool
	Frontmost                                 string // Bundle identifier, if available.
}

var (
	// ErrUnsupported reports a build or system without the native desktop driver.
	ErrUnsupported   = errors.New("computer_use: desktop requires macOS 14.2 or newer and cgo")
	ErrClosed        = errors.New("computer_use: session is closed")
	ErrLimit         = errors.New("computer_use: action budget exhausted")
	ErrObserve       = errors.New("computer_use: take a screenshot before sending input")
	ErrAuthorization = errors.New("computer_use: desktop requires a target bundle ID and an authorization callback")
)

// OpenDesktop binds the active window of one host-selected application.
// Calling this never grants OS permissions. A host must explicitly authorize
// both observation and input and separately opt into model-visible screenshots.
func OpenDesktop(bundleID string, opts Options) (*Session, error) {
	if bundleID == "" || opts.Authorize == nil {
		return nil, ErrAuthorization
	}
	driver, err := openDesktop(bundleID)
	if err != nil {
		return nil, err
	}
	s, err := New(driver, opts)
	if err != nil {
		_ = driver.Close()
	}
	return s, err
}

// Session serializes access to the driver and keeps at most one image in memory.
type Session struct {
	driver    Driver
	opts      Options
	tool      *tools.Tool
	life      context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error

	// gate is held throughout authorization, execution and local delivery.
	gate     chan struct{}
	count    int
	observed bool

	mu     sync.Mutex
	callID string
	jpeg   []byte
}

// New takes ownership of driver on success. Register Tool on an agent's
// pipeline and defer Close. WithScreenshots is optional.
func New(driver Driver, opts Options) (*Session, error) {
	if driver == nil || opts.MaxActions < 0 {
		return nil, errors.New("computer_use: invalid driver or action budget")
	}
	w, h := driver.Size()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("computer_use: invalid viewport %dx%d", w, h)
	}
	if opts.MaxActions == 0 {
		opts.MaxActions = 16
	}
	s := &Session{driver: driver, opts: opts, gate: make(chan struct{}, 1)}
	s.life, s.cancel = context.WithCancel(context.Background())
	s.tool = tools.NewComputerUseTool(w, h, s.execute)
	return s, nil
}

// Tool returns the schema and executor for tools.NewPipeline().WithTool.
func (s *Session) Tool() *tools.Tool { return s.tool }

// Close cancels pending work, drops the cached screenshot and closes the
// driver once. Close is safe to call concurrently with tool invocations.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.gate <- struct{}{}
		defer func() { <-s.gate }()
		s.remember("", nil)
		s.closeErr = s.driver.Close()
	})
	return s.closeErr
}

func (s *Session) execute(ctx context.Context, a tools.ComputerAction) (any, error) {
	select {
	case <-s.life.Done():
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	case s.gate <- struct{}{}:
	}
	defer func() { <-s.gate }()
	if s.life.Err() != nil {
		return nil, ErrClosed
	}
	if s.count >= s.opts.MaxActions {
		return nil, ErrLimit
	}
	if !s.observed && a.Action != "screenshot" {
		return nil, ErrObserve
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.life, cancel)
	defer stop()
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.opts.Authorize != nil {
		if err := s.opts.Authorize(ctx, a); err != nil {
			s.observed = false
			s.remember("", nil)
			return nil, err
		}
	}
	if s.life.Err() != nil {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.count++
	// If input was sent but capture failed, require a new observation before
	// allowing any more input. Never replay a side effect on a stale screen.
	s.observed = false
	s.remember("", nil)
	f, err := s.driver.Perform(ctx, a)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.observed = true
	if ec, ok := tools.ExecContextFrom(ctx); ok && ec.Request != nil {
		s.remember(ec.Request.CallID.Raw(), f.JPEG)
	}
	if s.opts.OnFrame != nil {
		s.opts.OnFrame(a, Frame{JPEG: slices.Clone(f.JPEG), Text: f.Text, Elements: slices.Clone(f.Elements)})
	}
	return Frame{Text: f.Text, Elements: slices.Clone(f.Elements)}, nil
}

func (s *Session) remember(id string, jpeg []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.callID, s.jpeg = id, slices.Clone(jpeg)
}

// WithScreenshots opts the supplied vision adapter into receiving the latest
// successful tool image. Do not share the wrapper between agents. A text-only
// adapter can use the same Tool without wrapping it.
func (s *Session) WithScreenshots(adapter llm.LLMAdapter) llm.LLMAdapter {
	return &visionAdapter{LLMAdapter: adapter, session: s}
}

type visionAdapter struct {
	llm.LLMAdapter
	session *Session
}

// Call IDs originate at the provider and can recur across steps. Check the
// nearest assistant tool batch as well, so a different tool reusing an ID
// cannot pick up an earlier screenshot.
func isComputerCall(messages []llm.Message, id string) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == llm.RoleAssistant {
			return slices.ContainsFunc(messages[i].Content, func(b llm.ContentBlock) bool {
				return b.Kind == llm.BlockToolUse && b.ToolCall != nil &&
					b.ToolCall.ID == id && b.ToolCall.Name == tools.ComputerUseName
			})
		}
		for _, b := range messages[i].Content {
			if b.Kind != llm.BlockToolResult {
				return false
			}
		}
	}
	return false
}

func (v *visionAdapter) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	s := v.session
	s.mu.Lock()
	id, jpeg := s.callID, s.jpeg
	s.mu.Unlock()
	if s.life.Err() != nil {
		return llm.Usage{}, ErrClosed
	}
	// Only enrich a matching result on the latest message. Copy the path
	// first so that requests reused for history or retries stay image-free.
	if i := len(req.Messages) - 1; i >= 0 && id != "" && len(jpeg) > 0 &&
		req.Messages[i].Role == llm.RoleUser && isComputerCall(req.Messages[:i], id) {
		for j, b := range req.Messages[i].Content {
			r := b.ToolResult
			if b.Kind != llm.BlockToolResult || r == nil || r.IsError || r.ToolUseID != id {
				continue
			}
			req.Messages = slices.Clone(req.Messages)
			req.Messages[i].Content = slices.Clone(req.Messages[i].Content)
			result := *r
			result.Image = &llm.ImageContent{URL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}
			req.Messages[i].Content[j].ToolResult = &result
			break
		}
	}
	return v.LLMAdapter.Chat(ctx, req, emit)
}
