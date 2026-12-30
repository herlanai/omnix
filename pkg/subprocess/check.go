package subprocess

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"time"
)

// RunCheck executes a fixed executable with no stdin, an explicit environment
// (nil means empty) and a shared stdout/stderr writer. It waits for completion
// and returns the exit code, or -1 on startup failure or signal termination.
// Cancellation targets the process group on Unix and uses taskkill /T on
// Windows. This is lifecycle management, not security isolation.
func RunCheck(ctx context.Context, argv []string, dir string, env []string, output io.Writer) (int, error) {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return -1, errors.New("check executable must be an absolute path")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append([]string{}, env...)
	cmd.Stdout, cmd.Stderr = output, output
	platformSetSysProcAttr(cmd)
	cmd.Cancel = func() error {
		killTree(cmd, 100)
		return nil
	}
	// An orphan holding an output descriptor must not block Wait forever.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return -1, err
	}
	// Unix descendants may outlive a parent that exited before cancellation.
	// Windows does not support signaling a group by negative PID.
	if pid := cmd.Process.Pid; pid > 1 {
		_ = platformSignalGroup(-pid, syscallSIGKILL)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return cmd.ProcessState.ExitCode(), err
}
