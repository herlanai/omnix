package coding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestCheckFixture runs inside a subprocess of the tests below.
func TestCheckFixture(t *testing.T) {
	if os.Getenv("OMNIX_CHECK_FIXTURE") != "1" {
		return
	}
	if os.Getenv("DEEPSEEK_API_KEY") != "" || os.Getenv("UNRELATED_SECRET") != "" || os.Getenv("GOWORK") != "off" {
		t.Fatal("unexpected child environment")
	}
	if arg := os.Args[len(os.Args)-1]; arg != "one argument $HOME" {
		t.Fatalf("unexpected argv: %q", arg)
	}
	content, err := os.ReadFile("source")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("begin check")
	if string(content) != "good" {
		fmt.Fprint(os.Stderr, strings.Repeat("界", 6000), "\nsource:1: broken\n")
		os.Exit(7)
	}
}

func fixtureOptions(t *testing.T) CheckOptions {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return CheckOptions{
		Commands: map[string][]string{"test": {self, "-test.run=^TestCheckFixture$", "--", "one argument $HOME"}},
		Env:      map[string]string{"OMNIX_CHECK_FIXTURE": "1", "GOWORK": "off", "GORACE": "atexit_sleep_ms=0"},
	}
}

func TestCheckTool(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "should not appear")
	t.Setenv("UNRELATED_SECRET", "should not appear")
	w := openFileWorkspace(t, t.TempDir())
	opts := fixtureOptions(t)
	checks, err := w.NewChecks(opts)
	if err != nil {
		t.Fatal(err)
	}
	// Host mutations after registration cannot change a model-visible command.
	opts.Commands["test"][3] = "changed"
	opts.Commands["other"] = opts.Commands["test"]
	opts.Env["GOWORK"] = "changed"
	tool := checks.Tool()
	if tool.Name != "run_check" || tool.ParallelSafe || w.ReadOnlyPipeline().Lookup(tool.Name) != nil {
		t.Fatal("run_check must be an explicit serial capability")
	}
	for _, args := range []map[string]any{
		{}, {"name": "other"}, {"name": "test", "args": []any{"extra"}}, {"name": "test", "cwd": ".."},
	} {
		fileCall(t, tool, args, "schema")
		if _, err := tool.Execute(t.Context(), args); err == nil {
			t.Fatalf("direct execution accepted %v", args)
		}
	}
	input := map[string]any{"name": "test"}
	if checks.Last() != (CheckResult{}) || checks.Passed("test") || checks.Remaining() != 4 {
		t.Fatal("invalid calls must not consume the budget")
	}
	fileCall(t, w.WriteFileTool(), map[string]any{"path": "source", "content": "bad"}, "")
	_, err = tool.Execute(t.Context(), input)
	if err == nil || !strings.Contains(err.Error(), "test failed (exit 7") || !strings.Contains(err.Error(), "begin check") ||
		!strings.Contains(err.Error(), "bytes omitted") || !strings.Contains(err.Error(), "source:1: broken") ||
		len(err.Error()) > 17<<10 || !utf8.ValidString(err.Error()) {
		t.Fatalf("missing or unbounded diagnostics: %.200v", err)
	}
	if checks.Last() != (CheckResult{Name: "test", ExitCode: 7, Runs: 1}) || checks.Passed("test") {
		t.Fatalf("incorrect result: %+v", checks.Last())
	}
	fileCall(t, w.ReadFileTool(), map[string]any{"path": "source"}, "")
	fileCall(t, w.EditFileTool(), map[string]any{"path": "source", "old_string": "bad", "new_string": "good"}, "")
	if got := fileCall(t, checks.Tool(), input, ""); !strings.Contains(got, "test passed (exit 0") || !checks.Passed("test") {
		t.Fatalf("did not pass: %q", got)
	}
	fileCall(t, w.WriteFileTool(), map[string]any{"path": "source", "content": "ignored"}, "already exists")
	if !checks.Passed("test") || checks.Passed("other") {
		t.Fatal("a rejected write must not invalidate the current result")
	}
	fileCall(t, w.WriteFileTool(), map[string]any{"path": "new", "content": "added"}, "")
	if checks.Passed("test") {
		t.Fatal("a newly created file must invalidate the previous pass")
	}
	fileCall(t, tool, input, "")
	fileCall(t, w.EditFileTool(), map[string]any{"path": "source", "old_string": "good", "new_string": "bad"}, "")
	if checks.Passed("test") {
		t.Fatal("an edit must invalidate the previous pass")
	}
	fileCall(t, tool, input, "source:1: broken")
	if checks.Remaining() != 0 || checks.Passed("test") || checks.Last().Runs != 4 {
		t.Fatalf("incorrect result after four runs: %+v", checks.Last())
	}
	fileCall(t, checks.Tool(), input, "budget exhausted")
}

func TestCheckTimeoutAndBusy(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	opts := fixtureOptions(t)
	opts.Timeout = time.Nanosecond
	opts.MaxRuns = 1
	c, err := w.NewChecks(opts)
	if err != nil {
		t.Fatal(err)
	}
	tool := c.Tool()
	input := map[string]any{"name": "test"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tool.Execute(ctx, input); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	w.mu.Lock()
	_, err = tool.Execute(t.Context(), input)
	w.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "busy") || c.Remaining() != 1 {
		t.Fatalf("workspace lock failed: %v", err)
	}
	if _, err := tool.Execute(t.Context(), input); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if c.Remaining() != 0 || c.Passed("test") {
		t.Fatal("timeout must consume an attempt")
	}
}

func TestCheckFailedRerunAndPatch(t *testing.T) {
	w := openFileWorkspace(t, t.TempDir())
	opts := fixtureOptions(t)
	opts.Commands["second"] = opts.Commands["test"]
	c, err := w.NewChecks(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.root.WriteFile("source", []byte("good"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := c.Tool()
	first := map[string]any{"name": "test"}
	fileCall(t, tool, first, "")
	fileCall(t, tool, map[string]any{"name": "second"}, "")
	if !c.Passed("test") || !c.Passed("second") {
		t.Fatal("checks should keep separate results at revision zero")
	}
	// External changes do not advance w.revision. A failed rerun must still
	// clear the previous pass for this name.
	if err := w.root.WriteFile("source", []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	fileCall(t, tool, first, "source:1: broken")
	if c.Passed("test") || !c.Passed("second") {
		t.Fatal("a failed rerun must clear only its own result")
	}
	patch := map[string]any{
		"changes": []any{map[string]any{"path": "added", "content": "new"}},
		"preview": true,
	}
	fileCall(t, w.ApplyPatchTool(), patch, "")
	if !c.Passed("second") {
		t.Fatal("preview invalidated checks")
	}
	patch["preview"] = false
	fileCall(t, w.ApplyPatchTool(), patch, "")
	if c.Passed("second") {
		t.Fatal("published patch did not invalidate checks")
	}
}

func TestChecksRejectInvalidConfigAndReplacedRoot(t *testing.T) {
	dir := t.TempDir()
	w := openFileWorkspace(t, dir)
	for _, opts := range []CheckOptions{
		{}, {Commands: map[string][]string{"": {"go"}}}, {Commands: map[string][]string{"test": {}}},
		{Commands: map[string][]string{"test": {"go", "bad\x00arg"}}},
		{Commands: map[string][]string{"test": {filepath.Join(dir, "missing")}}},
		{Commands: map[string][]string{"test": {"go"}}, Env: map[string]string{"bad=key": "value"}},
		{Commands: map[string][]string{"test": {"go"}}, MaxRuns: -1},
	} {
		if _, err := w.NewChecks(opts); err == nil {
			t.Fatalf("accepted %+v", opts)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("open directories may prevent renames on Windows")
	}
	c, err := w.NewChecks(fixtureOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fileCall(t, c.Tool(), map[string]any{"name": "test"}, "directory changed")
}

func TestCheckOutput(t *testing.T) {
	for _, n := range []int{0, 1, 8191, 8192, 8193, 16384, 16385, 200000} {
		raw := strings.Repeat("abcdefg", n/7+1)[:n]
		var b checkOutput
		for i := 0; i < n; i += 137 {
			b.Write([]byte(raw[i:min(n, i+137)]))
		}
		want := raw
		if n > 16384 {
			want = fmt.Sprintf("%s\n[%d bytes omitted]\n%s", raw[:8192], n-16384, raw[n-8192:])
		}
		if b.String() != want {
			t.Fatalf("unexpected output for %d bytes", n)
		}
	}
	if got := checkText("\x1b[36mfoo\x1b[0m\x00\r\nbar"); got != "foo\nbar" {
		t.Fatalf("unexpected control sequence: %q", got)
	}
}
