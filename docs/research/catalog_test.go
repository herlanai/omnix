package catalog

import (
	"crypto/sha256"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var online = flag.Bool("online", false, "verify all 200 pinned files against raw.githubusercontent.com")

func TestCatalog(t *testing.T) {
	entries, err := csv.NewReader(strings.NewReader(CSV())).ReadAll()
	if err != nil || len(entries) != 101 {
		t.Fatalf("expected 100 projects: %d %v", len(entries)-1, err)
	}
	text, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("sources.sha256")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 200 {
		t.Fatal("expected 200 checksums")
	}
	repo := regexp.MustCompile(`^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)
	sha := regexp.MustCompile(`^[a-f0-9]{40}$`)
	sum := regexp.MustCompile(`^[a-f0-9]{64}$`)
	slug := regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	seen := map[string]bool{}
	docs := map[string]bool{}
	for i, r := range entries[1:] {
		key := strings.ToLower(r[2])
		if len(r) != 10 || r[0] != fmt.Sprint(i+1) || !repo.MatchString(r[2]) || seen[key] || !sha.MatchString(r[4]) || r[7] == "" || r[8] == "" || r[9] == "" {
			t.Fatalf("invalid row %d", i+1)
		}
		seen[key] = true
		if !strings.Contains(string(text), fmt.Sprintf("| %d | [%s](%s) | [%s](%s) | %s | %s |", i+1, r[2], r[5], r[3], r[6], r[7], r[8])) {
			t.Fatalf("stale markdown row %d", i+1)
		}
		prefix := "https://github.com/" + r[2] + "/blob/" + r[4] + "/"
		for j, u := range []string{r[5], r[6]} {
			name, ok := strings.CutPrefix(u, prefix)
			digest, path, found := strings.Cut(lines[i*2+j], "  ")
			if !ok || !found || !sum.MatchString(digest) || !slug.MatchString(name) || name == "." || name == ".." || path != r[2]+"/"+r[4]+"/"+name {
				t.Fatalf("invalid source %d: %s", i+1, u)
			}
			if j == 0 {
				if docs[digest] {
					t.Errorf("duplicate README at %s", r[2])
				}
				docs[digest] = true
			}
		}
	}
	if !*online {
		return
	}
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, line := range lines {
		expected, path, _ := strings.Cut(line, "  ")
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://raw.githubusercontent.com/"+path, nil)
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			h := sha256.New()
			size, err := io.Copy(h, io.LimitReader(resp.Body, 4<<20))
			if err != nil || resp.StatusCode != 200 || size >= 4<<20 || fmt.Sprintf("%x", h.Sum(nil)) != expected {
				t.Errorf("%s: status=%d, %d bytes, digest=%x, err=%v", path, resp.StatusCode, size, h.Sum(nil), err)
			}
			time.Sleep(750 * time.Millisecond)
		})
	}
	wg.Wait()
}
