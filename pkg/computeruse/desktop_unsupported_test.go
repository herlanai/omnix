//go:build !darwin || !cgo

package computeruse

import (
	"errors"
	"testing"
)

func TestUnsupportedDesktop(t *testing.T) {
	if DesktopStatus() != (Permissions{}) || FocusedTextAreaEmpty("test.bundle") {
		t.Fatal("reported native capabilities on an unsupported platform")
	}
	if d, err := openDesktop("test.bundle"); !errors.Is(err, ErrUnsupported) || d != nil {
		t.Fatalf("unsupported desktop = %v, %v", d, err)
	}
}
