// Package skills implements six-layer discovery, change watching, and tool-skill
// (M40), matching core/skills and providers. Layers are project-omnix, project-agents,
// custom, user-omnix, user-agents, and bundled; lower ranks are more authoritative.
// A Windows-friendly polling watcher detects directory hash changes and emits
// skills/change; production may substitute fsnotify. The skill tool checks model
// and user invocation permissions and injects context.
package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Types.

// Skill describes a skill.
type Skill struct {
	// Name is the directory name or the stem of a flat Markdown file.
	Name string
	// Description defaults to the first Markdown line, or the name for scheduled skills.
	Description string
	// Schedule describes when a scheduler should consider this skill.
	Schedule string
	// Path identifies the source file.
	Path string
	// Rank indicates authority: project-omnix=0 is highest, bundled=5 is lowest.
	Rank int
	// ModelInvocable permits model invocation.
	ModelInvocable bool
	// UserInvocable permits user invocation.
	UserInvocable bool
	// Content contains instructions to inject into context.
	Content string
}

// SkillCandidate records a discovered rank and locator.
type SkillCandidate struct {
	// Rank indicates authority.
	Rank int
	// Locator identifies the source path.
	Locator string
}

// SkillLayer describes one skill directory layer.
type SkillLayer struct {
	// Title names the layer, such as project-omnix or bundled.
	Title string
	// Dir is the directory path.
	Dir string
	// Rank indicates authority.
	Rank int
}

// source anchors project paths at their trusted parent. The two legacy home
// layers remain flat-file only so upgrades never import new user-level skills.
type source struct {
	SkillLayer
	base, relative string
	flatOnly       bool
}

func projectSource(root, title, folder string, rank int) source {
	rel := filepath.Join(folder, "skills")
	return source{
		SkillLayer: SkillLayer{Title: title, Dir: filepath.Join(root, rel), Rank: rank},
		base:       filepath.Clean(root), relative: rel,
	}
}

// SkillRegistry stores the latest snapshot across ordered discovery layers.
type SkillRegistry struct {
	mu     sync.RWMutex
	layers []source
	skills map[string]*Skill
}

// NewProject limits discovery to this project's .omnix/skills and .agents/skills.
// Call Scan or ScanChecked to load the files.
func NewProject(root string) *SkillRegistry {
	return &SkillRegistry{layers: []source{
		projectSource(root, "project-omnix", ".omnix", 0),
		projectSource(root, "project-agents", ".agents", 1),
	}}
}

// New adds the traditional custom, user and bundled layers.
func New(root string) *SkillRegistry {
	r := NewProject(root)
	r.layers = append(r.layers, projectSource(root, "custom", ".config", 2))
	if home, err := os.UserHomeDir(); err == nil {
		for i, dir := range []string{".omnix", ".agents"} {
			layer := projectSource(home, "user-"+dir[1:], dir, i+3)
			layer.flatOnly = true
			r.layers = append(r.layers, layer)
		}
	}
	r.AddLayer(SkillLayer{Title: "bundled", Dir: filepath.Join("internal", "skills"), Rank: 5})
	return r
}

// AddLayer explicitly trusts an additional directory as a skill source.
func (r *SkillRegistry) AddLayer(l SkillLayer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.layers = append(r.layers, source{SkillLayer: l, base: l.Dir})
}

// Layers returns a snapshot of configured sources.
func (r *SkillRegistry) Layers() []SkillLayer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]SkillLayer, len(r.layers))
	for i, l := range r.layers {
		out[i] = l.SkillLayer
	}
	return out
}

// Scan refreshes the registry and skips invalid entries.
func (r *SkillRegistry) Scan() { _ = r.ScanChecked() }

// ScanChecked also reports malformed or unreadable skills. The new snapshot
// replaces the old one even on error so disabled or broken skills disappear.
// Lower ranks win, then earlier layers, then a directory over a flat file.
func (r *SkillRegistry) ScanChecked() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	merged := map[string]*Skill{}
	layers := append([]source(nil), r.layers...)
	sort.SliceStable(layers, func(i, j int) bool { return layers[i].Rank < layers[j].Rank })
	var issues []error
	for _, layer := range layers {
		if err := layer.scan(merged); err != nil {
			issues = append(issues, fmt.Errorf("skills: %s: %w", layer.Dir, err))
		}
	}
	for name, s := range merged {
		if s == nil {
			delete(merged, name)
		}
	}
	r.skills = merged
	return errors.Join(issues...)
}

// List returns detached copies in lexical name order.
func (r *SkillRegistry) List() []*Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Skill, 0, len(r.skills))
	for _, s := range r.skills {
		snapshot := *s
		out = append(out, &snapshot)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Schedulable returns model-invocable skills with explicit scheduling guidance.
// The guidance is natural language for the scheduler, not a timer expression.
func (r *SkillRegistry) Schedulable() []*Skill {
	return slices.DeleteFunc(r.List(), func(s *Skill) bool {
		return !s.ModelInvocable || s.Schedule == ""
	})
}

// Get returns a detached copy of a resolved skill.
func (r *SkillRegistry) Get(name string) (*Skill, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.skills[name]
	if !ok {
		return nil, false
	}
	snapshot := *s
	return &snapshot, true
}

// Candidates returns discovered rank/locator pairs.
func (r *SkillRegistry) Candidates() []SkillCandidate {
	list := r.List()
	out := make([]SkillCandidate, 0, len(list))
	for _, s := range list {
		out = append(out, SkillCandidate{Rank: s.Rank, Locator: s.Path})
	}
	return out
}

// Hash covers the whole resolved snapshot, including permissions, schedules
// and same-length edits. CatalogHash only covers model-visible descriptions.
func (r *SkillRegistry) Hash() string {
	list := r.List()
	if len(list) == 0 {
		return "empty"
	}
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(list)
	return hex.EncodeToString(h.Sum(nil))
}

// Stable skill catalog serialization and change-only injection (N04, D3).

// CatalogText lists model-invocable skills in lexical name order with fixed field
// ordering and no randomness or timestamps, producing identical bytes across calls.
func (r *SkillRegistry) CatalogText() string {
	list := slices.DeleteFunc(r.List(), func(s *Skill) bool { return !s.ModelInvocable })
	if len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<available_skills>\n")
	for _, s := range list {
		sb.WriteString("- ")
		sb.WriteString(escapeText(s.Name))
		sb.WriteString(" (rank ")
		sb.WriteString(fmt.Sprint(s.Rank))
		sb.WriteString("): ")
		sb.WriteString(escapeText(strings.Join(strings.Fields(s.Description), " ")))
		sb.WriteString("\n")
	}
	sb.WriteString("</available_skills>")
	return sb.String()
}

// CatalogHash returns the stable SHA-256 hex digest of CatalogText.
func (r *SkillRegistry) CatalogHash() string {
	return catalogHashOf(r.CatalogText())
}

func catalogHashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Injector returns catalog content only when its hash changes. An unchanged
// catalog is injected once on the first turn, then again only after changes.
type Injector struct {
	registry *SkillRegistry
	lastHash string
	injects  int
}

// NewInjector creates a change-only injector.
func NewInjector(r *SkillRegistry) *Injector {
	return &Injector{registry: r, lastHash: ""}
}

// MaybeInject returns and counts content on the first call or a catalog hash change.
func (in *Injector) MaybeInject() (content string, injected bool) {
	content = in.registry.CatalogText()
	hash := catalogHashOf(content)
	if hash == in.lastHash {
		return "", false
	}
	in.lastHash = hash
	in.injects++
	return content, true
}

// InjectCount returns the cumulative injection count.
func (in *Injector) InjectCount() int { return in.injects }

// Change watching (skills/change).

// Watch polls directories and invokes onChange when the hash changes, allowing
// skills/change events. Closing stop ends polling. This Windows-friendly backend
// can be replaced with fsnotify.
func (r *SkillRegistry) Watch(stop <-chan struct{}, interval time.Duration, onChange func(names []string)) {
	if interval <= 0 {
		interval = time.Second
	}
	r.Scan()
	cur := r.Hash()
	for {
		select {
		case <-stop:
			return
		case <-time.After(interval):
			r.Scan()
			newHash := r.Hash()
			if newHash != cur && onChange != nil {
				onChange(currentNames(r))
			}
			cur = newHash
		}
	}
}

// currentNames returns skill names in lexical order.
func currentNames(r *SkillRegistry) []string {
	list := r.List()
	names := make([]string, 0, len(list))
	for _, s := range list {
		names = append(names, s.Name)
	}
	return names
}

// ============================================================================
// tool-skill
// ============================================================================

// SkillTool implements skill(name).
type SkillTool struct {
	registry *SkillRegistry
}

// NewSkillTool creates a skill tool.
func NewSkillTool(r *SkillRegistry) *SkillTool { return &SkillTool{registry: r} }

// Resolve finds a skill and enforces invocation permissions. Missing skills
// return an error; model calls require ModelInvocable. The returned body is
// injected as an injected-context user message.
func (t *SkillTool) Resolve(name string, byModel bool) (string, error) {
	s, ok := t.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("skills: skill %q not found", name)
	}
	if byModel && !s.ModelInvocable {
		return "", fmt.Errorf("skills: %q is not model-invocable", name)
	}
	if !byModel && !s.UserInvocable {
		return "", fmt.Errorf("skills: %q is not user-invocable", name)
	}
	return s.Content, nil
}
