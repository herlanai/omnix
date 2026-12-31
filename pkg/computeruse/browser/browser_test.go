package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/herlanai/omnix/pkg/tools"
)

func TestOpenInvalid(t *testing.T) {
	for _, opts := range []Options{
		{}, {HTML: "   "}, {HTML: "<p>test</p>", Width: -1}, {HTML: "test", Height: 4097},
		{HTML: "test", InitialState: json.RawMessage("{broken")},
	} {
		if b, err := Open(t.Context(), opts); err == nil || b != nil {
			t.Fatalf("invalid browser options accepted: %+v", opts)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Open(ctx, Options{HTML: "test"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled context, got %v", err)
	}
}

// Set OMNIX_BROWSER_MODULE_DIR to a directory with playwright-core installed
// to exercise the complete Go-to-Chromium path on a local self-contained page.
func TestChromium(t *testing.T) {
	moduleDir := os.Getenv("OMNIX_BROWSER_MODULE_DIR")
	if moduleDir == "" {
		t.Skip("set OMNIX_BROWSER_MODULE_DIR to run real browser tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const page = `<!doctype html><html><body>
		<label>Title<input id="field"></label>
		<button onclick="document.querySelector('output').textContent = document.querySelector('input').value">Submit</button>
		<output></output>
		<p hidden>Hidden label</p>
		<div style="margin-top:700px">Off screen</div>
		<script>
		  window.omnix = {
		    state: () => ({value: document.querySelector('input').value}),
		    restore: data => {document.querySelector('input').value = data.value}
		  }
		</script>
		</body></html>`
	b, err := Open(ctx, Options{
		ModuleDir: moduleDir, HTML: page, Width: 480, Height: 260,
		InitialState: json.RawMessage(`{"value":"Go "}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if w, h := b.Size(); w != 480 || h != 260 {
		t.Fatal("incorrect size", w, h)
	}
	state := b.State()
	if string(state) != `{"value":"Go "}` {
		t.Fatal("expected restored initial state", string(state))
	}
	state[0] = '!'
	if !json.Valid(b.State()) {
		t.Fatal("host modified driver state")
	}

	first, err := b.Perform(ctx, tools.ComputerAction{Action: "screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	dims, err := jpeg.DecodeConfig(bytes.NewReader(first.JPEG))
	if err != nil || dims.Width != 480 || dims.Height != 260 {
		t.Fatalf("expected viewport-sized JPEG, got %+v, %v", dims, err)
	}
	if !strings.Contains(first.Text, "Submit") || strings.Contains(first.Text, "Hidden label") || strings.Contains(first.Text, "Off screen") ||
		len(first.Elements) != 2 || first.Elements[0].Name != "Title" || first.Elements[1].Name != "Submit" {
		t.Fatalf("invalid controls: %+v %q", first.Elements, first.Text)
	}

	if _, err := b.Perform(ctx, tools.ComputerAction{Action: "restore"}); err == nil {
		t.Fatal("accepted host-only state change")
	}
	for _, op := range []tools.ComputerAction{
		{Action: "click", X: first.Elements[0].X, Y: first.Elements[0].Y},
		{Action: "key", Key: "Control+a"},
		{Action: "type", Text: "Go 中文"},
		{Action: "click", X: first.Elements[1].X, Y: first.Elements[1].Y},
	} {
		if _, err := b.Perform(ctx, op); err != nil {
			t.Fatal(err)
		}
	}
	last, err := b.Perform(ctx, tools.ComputerAction{Action: "screenshot"})
	if err != nil || !strings.Contains(last.Text, "Go 中文") || string(b.State()) != `{"value":"Go 中文"}` {
		t.Fatalf("unexpected browser result: %v, %q, %s", err, last.Text, b.State())
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Perform(ctx, tools.ComputerAction{Action: "screenshot"}); err == nil {
		t.Fatal("actions continued after close")
	}
}
