//go:build !windows

package subprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestRunCheckCancellationClosesDescendantDescriptors(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := r.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// The grandchild ignores TERM and holds the inherited pipe open. EOF
	// after cancellation proves that the entire process group was stopped.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		argv := []string{sh, "-c", "(trap '' TERM; printf ready; exec sleep 20) & wait"}
		_, err := RunCheck(ctx, argv, dir, []string{"PATH=" + os.Getenv("PATH")}, w)
		done <- err
	}()
	buf := make([]byte, len("ready"))
	_, readErr := io.ReadFull(r, buf)
	cancel()
	runErr := <-done
	w.Close()
	if readErr != nil || string(buf) != "ready" || !errors.Is(runErr, context.Canceled) {
		t.Fatalf("child %q: read=%v run=%v", buf, readErr, runErr)
	}
	if _, err := r.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("descendant still holds output pipe: %v", err)
	}
}
