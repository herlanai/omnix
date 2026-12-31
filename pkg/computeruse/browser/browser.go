// Package browser provides an offline Chromium driver for computeruse. The
// host supplies a trusted, self-contained page. Model actions cannot replace
// the document or request arbitrary navigation, scripts, files or commands.
package browser

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/herlanai/omnix/pkg/computeruse"
	"github.com/herlanai/omnix/pkg/tools"
)

//go:embed driver.mjs
var driver string

// Options configures a new, ephemeral Chromium profile.
type Options struct {
	// HTML must be a trusted document controlled by the host. The page
	// may use embedded scripts and styles. Network resources are blocked.
	HTML string
	// ModuleDir is the trusted directory where Node can resolve
	// playwright-core. Empty uses the current working directory.
	ModuleDir string
	// Width and Height default to 900 and 560 CSS pixels respectively.
	Width, Height int
	// InitialState, if set, is passed as data to window.omnix.restore().
	// Host pages can also supply synchronous window.omnix.state() and
	// window.omnix.text() for persistence and custom visible text.
	InitialState json.RawMessage
}

// Browser is an isolated headless page. Always close it after use.
type Browser struct {
	width, height int
	cmd           *exec.Cmd
	cancel        context.CancelFunc
	in            io.WriteCloser
	out           *bufio.Scanner
	mu            sync.Mutex
	closed        bool
	state         json.RawMessage
}

var _ computeruse.Driver = (*Browser)(nil)

var errDriver = errors.New("computeruse: browser disconnected; check playwright-core and Chrome or Playwright Chromium")

// Open starts Node and the embedded driver. The context governs the entire
// lifetime of the page. Chrome must support its own process sandbox.
func Open(ctx context.Context, opts Options) (*Browser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Width == 0 {
		opts.Width = 900
	}
	if opts.Height == 0 {
		opts.Height = 560
	}
	if opts.Width < 1 || opts.Width > 4096 || opts.Height < 1 || opts.Height > 4096 {
		return nil, errors.New("computeruse: each viewport dimension must be between 1 and 4096")
	}
	if strings.TrimSpace(opts.HTML) == "" || len(opts.HTML) > 4<<20 {
		return nil, errors.New("computeruse: supply a trusted HTML document up to 4 MiB")
	}
	if len(opts.InitialState) > 512<<10 || len(opts.InitialState) > 0 && !json.Valid(opts.InitialState) {
		return nil, errors.New("computeruse: initial state must be valid JSON up to 512 KiB")
	}

	lifetime, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(lifetime, "node", "--input-type=module", "-e", driver)
	cmd.Dir = opts.ModuleDir
	// Pass just the host settings needed to locate the browser. In
	// particular, do not pass provider credentials or Node preload hooks.
	cmd.Env = []string{}
	for _, k := range []string{"PATH", "HOME", "LANG", "TMPDIR", "TEMP", "TMP", "USERPROFILE", "SYSTEMROOT", "LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PLAYWRIGHT_BROWSERS_PATH"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = in.Close()
		return nil, err
	}
	// EOF lets the driver close the browser and remove its temporary profile.
	cmd.Cancel = in.Close
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, errors.New("computeruse: cannot start Node.js; check the Node installation and module directory")
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(nil, 32<<20)
	b := &Browser{width: opts.Width, height: opts.Height, cmd: cmd, in: in, out: scanner, cancel: cancel}
	config := map[string]any{"html": opts.HTML, "width": opts.Width, "height": opts.Height}
	if len(opts.InitialState) > 0 {
		config["state"] = opts.InitialState
	}
	if _, err := b.exchange(ctx, config); err != nil {
		_ = b.Close()
		return nil, err
	}
	return b, nil
}

// Size reports the page viewport in CSS pixels.
func (b *Browser) Size() (int, int) { return b.width, b.height }

// State returns the page's latest application state, or nil if the page has no
// state hook. It is never included in the model-facing observation.
func (b *Browser) State() json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.state)
}

// Perform executes one action and captures the resulting page. Canceling
// an in-flight step closes the browser so a late reply cannot be reused.
func (b *Browser) Perform(ctx context.Context, action tools.ComputerAction) (computeruse.Frame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return computeruse.Frame{}, errors.New("computeruse: browser closed")
	}
	return b.exchange(ctx, action)
}

func (b *Browser) exchange(ctx context.Context, command any) (computeruse.Frame, error) {
	var frame computeruse.Frame
	if err := ctx.Err(); err != nil {
		return frame, err
	}
	stop := context.AfterFunc(ctx, b.cancel)
	defer stop()
	var reply struct {
		Image    []byte                `json:"image"`
		Text     string                `json:"text"`
		Elements []computeruse.Element `json:"elements"`
		State    json.RawMessage       `json:"state"`
		Error    string                `json:"error"`
	}
	ok := json.NewEncoder(b.in).Encode(command) == nil && b.out.Scan() &&
		json.Unmarshal(b.out.Bytes(), &reply) == nil
	if err := ctx.Err(); err != nil {
		return frame, err
	}
	if !ok {
		b.cancel()
		return frame, errDriver
	}
	if reply.Error != "" {
		return frame, errors.New("computeruse: " + reply.Error)
	}
	b.state = reply.State
	return computeruse.Frame{JPEG: reply.Image, Text: reply.Text, Elements: reply.Elements}, nil
}

// Close terminates the browser and releases its temporary profile.
func (b *Browser) Close() error {
	b.cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	b.state = nil
	err := b.cmd.Wait()
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}
