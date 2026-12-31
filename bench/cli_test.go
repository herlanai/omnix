//go:build darwin || linux

// Package bench compares complete CLI processes using a local fixture, without
// any model account. The two programs are optional and must be selected by
// the operator. See docs/validation.md for the exact commands and limitations.
package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	bin     = flag.String("omnix", "", "path of the built OmniX CLI")
	pi      = flag.String("pi", "", "path of the installed Pi CLI")
	repeats = flag.Int("rounds", 20, "paired rounds after one warmup pair")
	delay   = flag.Duration("delay", 0, "artificial latency per model response")
)

type object = map[string]any

const marker = "fixture-4a7ce9"

type sample struct {
	CLI          string `json:"cli"`
	Task         string `json:"task"`
	Microseconds int64  `json:"us"`
	RSS          int64  `json:"rss_bytes"`
	Requests     int32  `json:"requests"`
}

func fixture(t *testing.T, count *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var q struct {
			Model    string
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
			Tools  []struct{ Function struct{ Name string } }
			Stream bool
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil || q.Model != "fixture" || len(q.Messages) == 0 || !q.Stream || len(q.Tools) > 1 {
			t.Errorf("unexpected model request path=%s tools=%v", r.URL.Path, q.Tools)
			http.Error(w, "bad request", 400)
			return
		}
		last := q.Messages[len(q.Messages)-1]
		finish := "stop"
		delta := object{"role": "assistant", "content": "ack"}
		if len(q.Tools) > 0 {
			name := q.Tools[0].Function.Name
			if name != "read_file" && name != "read" {
				t.Errorf("unexpected permission %s", name)
				http.Error(w, "denied", 400)
				return
			}
			if last.Role == "user" {
				finish = "tool_calls"
				delta = object{"role": "assistant", "tool_calls": []object{{"index": 0, "type": "function", "id": "call_bench_1", "function": object{"name": name, "arguments": `{"path":"fixture.txt"}`}}}}
			} else if last.Role != "tool" || !bytes.Contains(last.Content, []byte(marker)) {
				t.Error("missing file evidence")
				http.Error(w, "missing evidence", 400)
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if *delay > 0 {
			time.Sleep(*delay)
		}
		send := func(d object, reason any) {
			b, _ := json.Marshal(object{"id": "chatcmpl-test", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "fixture", "choices": []object{{"index": 0, "delta": d, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		send(delta, nil)
		send(object{}, finish)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

// TestCompareCLI alternates order and checks both the response and the file
// evidence in the second HTTP request. It never uses the user's Pi profile.
func TestCompareCLI(t *testing.T) {
	if *bin == "" || *pi == "" {
		t.Skip("requires explicit -omnix and -pi flags")
	}
	if *repeats < 1 || *repeats > 200 || *delay < 0 || *delay > time.Second {
		t.Fatal("bad settings")
	}
	var calls atomic.Int32
	server := httptest.NewServer(fixture(t, &calls))
	defer server.Close()
	root := t.TempDir()
	home, work := filepath.Join(root, "home"), filepath.Join(root, "project")
	cfg := filepath.Join(home, "pi")
	for _, p := range []string{cfg, work} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	endpoint := server.URL + "/v1"
	providers := object{"providers": object{"localfixture": object{"baseUrl": endpoint, "api": "openai-completions", "apiKey": "local-fixture", "models": []object{{"id": "fixture", "name": "fixture", "reasoning": false}}}}}
	config, err := json.Marshal(providers)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg, "models.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work, "fixture.txt"), []byte(marker+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + root, "PI_CODING_AGENT_DIR=" + cfg, "PI_OFFLINE=1", "NO_COLOR=1", "LANG=en_US.UTF-8"}
	run := func(cli, task string) sample {
		t.Helper()
		program := *bin
		prompt := "Reply ack"
		if task == "read" {
			prompt = "Read fixture.txt, then reply ack"
		}
		var args []string
		if cli == "pi" {
			program = *pi
			args = []string{"--offline", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--provider", "localfixture", "--model", "fixture", "--thinking", "off", "-p"}
			if task == "read" {
				args = append(args, "--tools", "read")
			} else {
				args = append(args, "--no-tools")
			}
		} else {
			args = []string{"run", "-provider", "openai", "-model", "fixture", "-base-url", endpoint, "-out", filepath.Join(root, "out")}
			if task == "read" {
				args = append(args, "-workspace", ".", "-allow", "read_file")
			} else {
				args = append(args, "-allow=")
			}
		}
		if !filepath.IsAbs(program) {
			t.Fatal("use absolute paths for the CLI binaries")
		}
		ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
		defer stop()
		command := exec.CommandContext(ctx, program, append(args, prompt)...)
		command.Dir = work
		command.Env = env
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		calls.Store(0)
		start := time.Now()
		err := command.Run()
		elapsed := time.Since(start)
		want := int32(1)
		if task == "read" {
			want = 2
		}
		if err != nil || strings.TrimSpace(stdout.String()) != "ack" || calls.Load() != want {
			t.Fatalf("%s %s: %v (%d requests), stdout=%q stderr=%q", cli, task, err, calls.Load(), stdout.String(), stderr.String())
		}
		rss := int64(command.ProcessState.SysUsage().(*syscall.Rusage).Maxrss)
		if runtime.GOOS == "linux" {
			rss *= 1024
		}
		return sample{cli, task, elapsed.Microseconds(), rss, calls.Load()}
	}
	var all []sample
	for _, task := range []string{"text", "read"} {
		for i := -1; i < *repeats; i++ {
			order := []string{"omnix", "pi"}
			if i%2 != 0 {
				slices.Reverse(order)
			}
			for _, cli := range order {
				s := run(cli, task)
				if i >= 0 {
					all = append(all, s)
				}
			}
		}
		for _, name := range []string{"omnix", "pi"} {
			var times, rss []int64
			for _, s := range all {
				if s.CLI == name && s.Task == task {
					times = append(times, s.Microseconds)
					rss = append(rss, s.RSS)
				}
			}
			slices.Sort(times)
			slices.Sort(rss)
			t.Logf("task=%s cli=%s n=%d delay=%s median=%.3fms p95=%.3fms median_rss=%.2fMiB", task, name, *repeats, *delay, median(times)/1000, float64(times[int(math.Ceil(.95*float64(len(times))))-1])/1000, median(rss)/(1<<20))
		}
	}
	raw, _ := json.Marshal(object{"platform": runtime.GOOS + "/" + runtime.GOARCH, "go": runtime.Version(), "delay_ms": delay.Milliseconds(), "samples": all})
	fmt.Printf("BENCHMARK %s\n", raw)
}

func median(s []int64) float64 { return (float64(s[(len(s)-1)/2]) + float64(s[len(s)/2])) / 2 }
