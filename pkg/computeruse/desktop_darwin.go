//go:build darwin && cgo

package computeruse

/*
#cgo CFLAGS: -fblocks -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework ApplicationServices -framework ImageIO -framework ScreenCaptureKit
#include "desktop_darwin.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/herlanai/omnix/pkg/tools"
)

// DesktopStatus checks existing macOS access without prompting or capturing.
func DesktopStatus() Permissions {
	if !C.ox_supported() {
		return Permissions{}
	}
	name := C.ox_frontmost()
	defer C.free(unsafe.Pointer(name))
	return Permissions{
		Supported: true, ScreenRecording: bool(C.ox_has_screen()),
		Accessibility: bool(C.ox_has_access()), Frontmost: C.GoString(name),
	}
}

type desktopDriver struct {
	bundle string
	window C.OXWindow
}

// FocusedTextAreaEmpty checks whether the selected application's focused
// window has an empty AXTextArea focused, without reading document contents.
// It returns false if the app does not expose the necessary attributes.
func FocusedTextAreaEmpty(bundleID string) bool {
	if bundleID == "" || strings.ContainsRune(bundleID, 0) || !bool(C.ox_supported()) {
		return false
	}
	name := C.CString(bundleID)
	defer C.free(unsafe.Pointer(name))
	return bool(C.ox_empty_text_area(name))
}

// Avoid interleaving drag, input and capture from multiple desktop sessions.
var desktopBusy = make(chan struct{}, 1)

func openDesktop(bundleID string) (Driver, error) {
	if bundleID == "" || strings.ContainsRune(bundleID, 0) {
		return nil, ErrAuthorization
	}
	if !C.ox_supported() {
		return nil, ErrUnsupported
	}
	w, err := focusedWindow(bundleID)
	if err != nil {
		return nil, err
	}
	return &desktopDriver{bundleID, w}, nil
}

func focusedWindow(bundle string) (C.OXWindow, error) {
	var w C.OXWindow
	if !C.ox_has_screen() || !C.ox_has_access() {
		return w, errors.New("computer_use: grant Screen & System Audio Recording and Accessibility to the host in macOS Privacy & Security")
	}
	name := C.CString(bundle)
	defer C.free(unsafe.Pointer(name))
	if !C.ox_focused(name, &w) {
		return w, errors.New("computer_use: focus a normal window of the selected app fully inside the main display")
	}
	return w, nil
}

func (d *desktopDriver) Size() (int, int) { return int(d.window.width), int(d.window.height) }
func (d *desktopDriver) Close() error     { return nil }

func (d *desktopDriver) verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w, err := focusedWindow(d.bundle)
	if err != nil {
		return err
	}
	if w != d.window {
		return errors.New("computer_use: target window or display changed; open a new session")
	}
	return ctx.Err()
}

func (d *desktopDriver) Perform(ctx context.Context, a tools.ComputerAction) (Frame, error) {
	select {
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case desktopBusy <- struct{}{}:
		defer func() { <-desktopBusy }()
	}
	if err := d.verify(ctx); err != nil {
		return Frame{}, err
	}
	if a.Action != "screenshot" {
		if err := d.input(ctx, a); err != nil {
			return Frame{}, err
		}
		// Allow the target's event loop to process input before the next observation.
		select {
		case <-ctx.Done():
			return Frame{}, ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
		if err := d.verify(ctx); err != nil {
			return Frame{}, err
		}
	}
	var n C.int
	jpeg := C.ox_screenshot(d.window, &n)
	if jpeg == nil {
		return Frame{}, errors.New("computer_use: window capture failed; verify Screen Recording access and window visibility")
	}
	defer C.free(jpeg)
	if err := d.verify(ctx); err != nil {
		return Frame{}, err
	}
	return Frame{JPEG: C.GoBytes(jpeg, n), Text: fmt.Sprintf("Window %dx%d. Coordinates are relative to its top left.", d.window.width, d.window.height)}, nil
}

var errEvent = errors.New("computer_use: could not create input event")
var errCovered = errors.New("computer_use: input point is outside or obscured by another window")

// Virtual key codes from macOS Events.h. Control+a represents Select All,
// which uses Command on macOS. Arbitrary shortcuts are not accepted.
var desktopKeys = map[string]uint16{
	"Enter": 36, "Tab": 48, "Shift+Tab": 48, "Backspace": 51,
	"Escape": 53, "Space": 49, "Delete": 117, "Home": 115, "End": 119,
	"ArrowUp": 126, "ArrowDown": 125, "ArrowLeft": 123, "ArrowRight": 124,
	"Control+a": 0,
}

func (d *desktopDriver) input(ctx context.Context, a tools.ComputerAction) error {
	w := d.window
	switch a.Action {
	case "key":
		code, ok := desktopKeys[a.Key]
		if !ok || !bool(C.ox_key(w, C.uint16_t(code), C.bool(a.Key == "Shift+Tab"), C.bool(a.Key == "Control+a"), nil, 0)) {
			return errEvent
		}
	case "type":
		return typeUnicode(a.Text, func(part []uint16) error {
			if err := d.verify(ctx); err != nil {
				return err
			}
			if !C.ox_key(w, 0, false, false, (*C.uint16_t)(&part[0]), C.int(len(part))) {
				return errEvent
			}
			return nil
		})
	case "scroll":
		if !C.ox_visible(w, w.width/2, w.height/2) {
			return errCovered
		}
		if !C.ox_scroll(w, C.int(a.DeltaX), C.int(a.DeltaY)) {
			return errEvent
		}
	case "click", "double_click", "move", "drag":
		return d.pointer(ctx, a)
	default:
		return errors.New("computer_use: unsupported action")
	}
	return nil
}

// Use bounded UTF-16 chunks without splitting supplementary characters or
// replacing clipboard contents. The native call consumes each chunk in place.
func typeUnicode(text string, send func([]uint16) error) error {
	units := utf16.Encode([]rune(text))
	for len(units) > 0 {
		end := min(16, len(units))
		if utf16.IsSurrogate(rune(units[end-1])) && units[end-1] <= 0xdbff {
			end--
		}
		if err := send(units[:end]); err != nil {
			return err
		}
		units = units[end:]
	}
	return nil
}

func (d *desktopDriver) pointer(ctx context.Context, a tools.ComputerAction) error {
	w := d.window
	x, y := C.int(a.X), C.int(a.Y)
	if !C.ox_visible(w, x, y) {
		return errCovered
	}
	if a.Action == "move" {
		if !C.ox_mouse(w, C.OX_MOVE, x, y, 0) {
			return errEvent
		}
		return nil
	}
	if a.Action == "drag" {
		if !C.ox_visible(w, C.int(a.ToX), C.int(a.ToY)) {
			return errCovered
		}
		if !C.ox_mouse(w, C.OX_DOWN, x, y, 1) {
			return errEvent
		}
		// Release at the last verified point even on cancellation.
		defer func() { C.ox_mouse(w, C.OX_UP, x, y, 1) }()
		for i := 1; i <= 12; i++ {
			if err := d.verify(ctx); err != nil {
				return err
			}
			nx, ny := C.int(a.X+(a.ToX-a.X)*i/12), C.int(a.Y+(a.ToY-a.Y)*i/12)
			if !C.ox_visible(w, nx, ny) {
				return errCovered
			}
			if !C.ox_mouse(w, C.OX_DRAG, nx, ny, 1) {
				return errEvent
			}
			x, y = nx, ny
		}
		return nil
	}
	if !C.ox_mouse(w, C.OX_DOWN, x, y, 1) || !C.ox_mouse(w, C.OX_UP, x, y, 1) {
		return errEvent
	}
	if a.Action == "double_click" {
		if err := d.verify(ctx); err != nil {
			return err
		}
		if !C.ox_visible(w, x, y) {
			return errCovered
		}
		if !C.ox_mouse(w, C.OX_DOWN, x, y, 2) || !C.ox_mouse(w, C.OX_UP, x, y, 2) {
			return errEvent
		}
	}
	return nil
}
