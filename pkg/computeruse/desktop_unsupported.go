//go:build !darwin || !cgo

package computeruse

// DesktopStatus reports an unavailable desktop driver on this build.
func DesktopStatus() Permissions { return Permissions{} }

// FocusedTextAreaEmpty reports false without native desktop support.
func FocusedTextAreaEmpty(string) bool { return false }

func openDesktop(string) (Driver, error) { return nil, ErrUnsupported }
