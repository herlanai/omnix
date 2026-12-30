package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSchedulableSkills(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, ".agents/skills/check/SKILL.md", "\ufeff---\r\nname: check\r\ndescription: >\r\n  Inspect routes:\r\n  client and server\r\nschedule: |\r\n  After edits\r\n  ---\r\n  Before review\r\nuser-invocable: false\r\nmetadata: {label: inspect}\r\n---\r\nCheck.\r\n---\r\nmodel-invocable: false\r\n")
	writeFixture(t, dir, ".agents/skills/verify/SKILL.md", "---\nschedule: 'When ready'\n---\nVerify.")
	writeFixture(t, dir, ".agents/skills/manual/SKILL.md", "---\nschedule: Always\nmodel-invocable: true\ndisable-model-invocation: true\n---\nManual.")
	writeFixture(t, dir, ".agents/skills/disabled/SKILL.md", "---\nschedule: Always\nmodel-invocable: false\n---\nDisabled.")
	writeFixture(t, dir, ".agents/skills/help/SKILL.md", "A regular skill.\nschedule: ordinary text")
	writeFixture(t, dir, ".agents/skills/other/README.md", "No skill here.")
	r := NewProject(dir)
	if err := r.ScanChecked(); err != nil {
		t.Fatal(err)
	}
	got := r.Schedulable()
	if len(got) != 2 || got[0].Name != "check" || got[1].Name != "verify" || got[1].Description != "verify" || len(r.List()) != 5 {
		t.Fatalf("unexpected registry: %s", r.CatalogText())
	}
	s := got[0]
	if s.Description != "Inspect routes: client and server" || s.Schedule != "After edits\n---\nBefore review" || s.Content != "Check.\r\n---\r\nmodel-invocable: false\r\n" || s.UserInvocable {
		t.Fatalf("metadata or body lost: %+v", s)
	}
	if _, err := NewSkillTool(r).Resolve("check", false); err == nil {
		t.Fatal("user invocation allowed")
	}
	if _, err := NewSkillTool(r).Resolve("manual", true); err == nil || strings.Contains(r.CatalogText(), "manual") {
		t.Fatal("manual skill exposed to model")
	}
	got[0].Content = "changed"
	r.List()[0].Name = "changed"
	prior, _ := r.Get("check")
	prior.Schedule = ""
	if next := r.Schedulable(); len(next) != 2 || next[0].Name != "check" || next[0].Content == "changed" {
		t.Fatal("caller mutated registry")
	}
}

func TestCheckedScanRejectsBrokenOverrides(t *testing.T) {
	dir := t.TempDir()
	const ok = "---\nschedule: After edits\n---\nReview"
	const source = ".omnix/skills/review/SKILL.md"
	writeFixture(t, dir, source, ok)
	writeFixture(t, dir, ".agents/skills/review/SKILL.md", ok)
	writeFixture(t, dir, ".omnix/skills/review.md", "Flat sibling")
	writeFixture(t, dir, ".agents/skills/help.md", "Description: Documentation: local\nRead this")
	r := NewProject(dir)
	if err := r.ScanChecked(); err != nil {
		t.Fatal(err)
	}
	if s, ok := r.Get("review"); !ok || s.Rank != 0 || s.Content != "Review" {
		t.Fatalf("wrong winner: %+v", s)
	}
	for _, bad := range []string{
		"---\nname: review\n", "---\nname: [broken\n---\nReview",
		"---\nname: another\n---\nReview", "---\nschedule: true\n---\nReview",
		"---\nmodel-invocable: null\n---\nReview", "---\nuser-invocable: \"false\"\n---\nReview",
		"---\ndisable-model-invocation: no\n---\nReview", "---\nschedule: A\nschedule: B\n---\nReview",
		"---\nschedule: A\n--- # second document\nmodel-invocable: false\n---\nReview",
		"---\nschedule: Always\n---\n", "abc\x00", "\xff", strings.Repeat("x", maxSkillBytes+1),
	} {
		writeFixture(t, dir, source, bad)
		if err := r.ScanChecked(); err == nil || !strings.Contains(err.Error(), "review") {
			t.Fatalf("accepted invalid input %.50q: %v", bad, err)
		}
		if _, ok := r.Get("review"); ok {
			t.Fatal("stale or lower-priority review skill active")
		}
		if s, ok := r.Get("help"); !ok || s.Description != "Documentation: local" || s.Content != "Read this" {
			t.Fatalf("lost valid sibling: %+v", s)
		}
	}
}

func TestSkillHashIncludesSameLengthChanges(t *testing.T) {
	dir := t.TempDir()
	r := NewProject(dir)
	var lastHash, catalog string
	for i, body := range []string{"When ready\n---\nabc", "When ready\n---\ndef", "When built\n---\ndef"} {
		writeFixture(t, dir, ".agents/skills/review/SKILL.md", "---\ndescription: Check\nschedule: "+body)
		r.Scan()
		if h := r.Hash(); h == lastHash || h == "empty" {
			t.Fatalf("unchanged hash at %d", i)
		}
		if i != 0 && catalog != r.CatalogHash() {
			t.Fatal("unchanged descriptions should not invalidate model catalog")
		}
		lastHash, catalog = r.Hash(), r.CatalogHash()
	}
}

func TestSkillProjectIsolation(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFixture(t, home, ".agents/skills/hidden/SKILL.md", "Hidden")
	writeFixture(t, home, ".agents/skills/manual.md", "**Description:** helper\n- model-invocable: false\nManual")
	writeFixture(t, root, ".config/skills/extra.md", "Extra")
	r := NewProject(root)
	r.Scan()
	if len(r.List()) != 0 {
		t.Fatalf("nonproject skills loaded: %v", r.List())
	}
	full := New(root)
	full.Scan()
	if _, ok := full.Get("hidden"); ok {
		t.Fatal("implicit home directory discovery")
	}
	if s, ok := full.Get("manual"); !ok || s.Description != "helper" || s.ModelInvocable || s.Content != "Manual" {
		t.Fatalf("legacy skill: %+v", s)
	}
	if err := os.Symlink(filepath.Join(home, ".agents"), filepath.Join(root, ".agents")); err != nil {
		t.Skip(err)
	}
	if err := r.ScanChecked(); err == nil || len(r.List()) != 0 {
		t.Fatalf("followed external layer: %v", err)
	}
}

func TestSkillFileSymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFixture(t, outside, "SKILL.md", "Secret")
	writeFixture(t, root, ".agents/skills/check/README.md", "Ignored")
	if err := os.Symlink(filepath.Join(outside, "SKILL.md"), filepath.Join(root, ".agents", "skills", "check", "SKILL.md")); err != nil {
		t.Skip(err)
	}
	r := NewProject(root)
	if err := r.ScanChecked(); err == nil || len(r.List()) != 0 {
		t.Fatalf("followed external file: %v", err)
	}
}
