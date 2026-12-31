//go:build darwin && cgo

package computeruse

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/herlanai/omnix/pkg/tools"
)

// All driver tests are non-interactive. None require access to a window.
func TestDesktopUnicodeChunks(t *testing.T) {
	text := strings.Repeat("测试0123456789012🚲", 3)
	var parts []string
	err := typeUnicode(text, func(units []uint16) error {
		if len(units) == 0 || len(units) > 16 {
			t.Fatalf("invalid UTF-16 event length %d", len(units))
		}
		parts = append(parts, string(utf16.Decode(units)))
		return nil
	})
	if err != nil || len(parts) < 2 || strings.Join(parts, "") != text {
		t.Fatalf("damaged surrogate pair: %q (%v)", parts, err)
	}
	calls := 0
	err = typeUnicode(text, func([]uint16) error {
		calls++
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("continued sending after cancellation: calls=%d, err=%v", calls, err)
	}
}

func TestDesktopRejectsInvalidTargetBeforePreflight(t *testing.T) {
	for _, id := range []string{"", "app.id\x00mismatch"} {
		if FocusedTextAreaEmpty(id) {
			t.Fatalf("invalid target passed text area check %q", id)
		}
		if d, err := openDesktop(id); d != nil || !errors.Is(err, ErrAuthorization) {
			t.Fatalf("accepted invalid target %q", id)
		}
	}
}

func TestDesktopKeysMatchSchema(t *testing.T) {
	keys := tools.NewComputerUseTool(1, 1, nil).Schema.Properties["key"].Enum
	if len(keys) != len(desktopKeys) {
		t.Fatal("desktop key bindings differ from the allowed key set")
	}
	for _, key := range keys {
		if _, ok := desktopKeys[key.(string)]; !ok {
			t.Errorf("missing native binding for %q", key)
		}
	}
}
