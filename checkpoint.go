package omnix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Store holds a single private conversation. Load returns (0, nil, nil) for
// an absent checkpoint. Save must atomically advance expected to expected+1,
// returning ErrConflict if a different writer has already advanced it.
type Store interface {
	Load(ctx context.Context) (revision uint64, data []byte, err error)
	Save(ctx context.Context, expected uint64, data []byte) error
}

// FileStore is a host-selected file in an existing private directory. It uses
// a short-lived exclusive .lock file, a synced staging file and atomic rename.
// A crash while saving can leave a lock. Remove it only after verifying that
// no writer is active. The checkpoint can include sensitive tool data.
type FileStore string

const maxCheckpoint = 64 << 20

type envelope struct {
	Revision uint64          `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

func (s FileStore) Load(ctx context.Context) (uint64, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	f, err := os.Open(string(s))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCheckpoint+1))
	if err != nil {
		return 0, nil, err
	}
	var e envelope
	if len(raw) > maxCheckpoint || json.Unmarshal(raw, &e) != nil || e.Revision == 0 || len(e.Data) == 0 {
		return 0, nil, errors.New("omnix: invalid checkpoint file")
	}
	return e.Revision, e.Data, nil
}

func (s FileStore) Save(ctx context.Context, expected uint64, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := string(s)
	lock, err := os.OpenFile(path+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: checkpoint locked", ErrConflict)
	}
	if err != nil {
		return err
	}
	defer os.Remove(lock.Name())
	if err := lock.Close(); err != nil {
		return err
	}
	rev, _, err := s.Load(ctx)
	if err != nil {
		return err
	}
	if rev != expected {
		return ErrConflict
	}
	body, err := json.Marshal(envelope{Revision: rev + 1, Data: data})
	if err != nil {
		return err
	}
	if len(body) > maxCheckpoint {
		return errors.New("omnix: checkpoint exceeds 64 MiB")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".omnix-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type snapshot struct {
	Format   int         `json:"format"`
	History  [][]Message `json:"history,omitempty"`
	Work     *work       `json:"work,omitempty"`
	revision uint64
}

// completedCall is a known result within a group that also has unknown
// outcomes. Keep it durable until dispatch can record the whole group in order.
type completedCall struct {
	Reused bool       `json:"reused,omitempty"`
	Text   string     `json:"text,omitempty"`
	Error  string     `json:"error,omitempty"`
	Files  []Artifact `json:"files,omitempty"`
}

type work struct {
	Repairing bool                     `json:"repairing,omitempty"`
	Settled   map[string]completedCall `json:"settled,omitempty"`
	Task      Task                     `json:"task"`
	Messages  []Message                `json:"messages"`
	Result    Result                   `json:"result"`
	Queue     []Call                   `json:"queue,omitempty"`
	Admitted  []string                 `json:"admitted"`
	InFlight  int                      `json:"in_flight,omitempty"`
	Reviews   map[string]reviewState   `json:"reviews,omitempty"`
}

func (a *Agent) load(ctx context.Context) error {
	rev, data, err := a.cfg.Store.Load(ctx)
	if err != nil {
		return err
	}
	var state snapshot
	if rev != 0 || len(data) != 0 {
		if rev == 0 || json.Unmarshal(data, &state) != nil || state.Format != 1 {
			return errors.New("omnix: unsupported or damaged checkpoint")
		}
		if w := state.Work; w != nil {
			if w.Task.Allow == nil || len(w.Messages) == 0 || w.InFlight < 0 || w.InFlight > len(w.Queue) ||
				(len(w.Queue) > 0 && w.Admitted == nil) || !w.validReviews() || !w.validBatch() {
				return errors.New("omnix: inconsistent task checkpoint")
			}
		}
	}
	state.revision = rev
	a.state = state
	return nil
}

// Complete the commit even when a tool or its parent timed out. Otherwise a
// successful side effect could be lost when its caller cancels.
func (a *Agent) commit(ctx context.Context) error {
	if a.cfg.Store == nil {
		return nil
	}
	a.state.Format = 1
	data, err := json.Marshal(a.state)
	if err != nil {
		return err
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err = a.cfg.Store.Save(save, a.state.revision, data); err != nil {
		return fmt.Errorf("omnix: save: %w", err)
	}
	a.state.revision++
	return nil
}

func (a *Agent) saveError(ctx context.Context, original error) error {
	if err := a.commit(ctx); err != nil {
		return errors.Join(original, err)
	}
	return original
}

func (w *work) validBatch() bool {
	if w.InFlight == 0 {
		return len(w.Settled) == 0
	}
	if len(w.Settled) >= w.InFlight {
		return false
	}
	seen := map[string]bool{}
	matches := 0
	for _, c := range w.Queue[:w.InFlight] {
		if c.ID == "" || seen[c.ID] {
			return false
		}
		seen[c.ID] = true
		if _, ok := w.Settled[c.ID]; ok {
			matches++
		}
	}
	return matches == len(w.Settled)
}

// InDoubt returns a detached copy of the batch whose outcome is unknown.
func (a *Agent) InDoubt(ctx context.Context) ([]Call, error) {
	if err := a.enter(ctx); err != nil {
		return nil, err
	}
	defer a.leave()
	w := a.state.Work
	if w == nil || w.InFlight == 0 {
		return nil, nil
	}
	var pending []Call
	for _, c := range w.Queue[:w.InFlight] {
		if _, ok := w.Settled[c.ID]; !ok {
			pending = append(pending, c)
		}
	}
	return cloneCalls(pending), nil
}

// Resolution records an independently checked outcome in model request order.
// Set Error for a failed or intentionally skipped call. No tool is executed.
type Resolution struct {
	ID    string
	Value any
	Error string
}

func (a *Agent) Reconcile(ctx context.Context, outcomes []Resolution) error {
	if err := a.enter(ctx); err != nil {
		return err
	}
	defer a.leave()
	w := a.state.Work
	if w == nil || w.InFlight == 0 {
		return ErrIdle
	}
	if len(outcomes) != w.InFlight-len(w.Settled) {
		return errors.New("omnix: supply one outcome per interrupted call")
	}
	results := make([]outcome, w.InFlight)
	for i, c := range w.Queue[:w.InFlight] {
		if known, ok := w.Settled[c.ID]; ok {
			results[i] = outcome{reused: known.Reused, content: known.Text, failure: known.Error, artifacts: known.Files}
			continue
		}
		x := outcomes[0]
		outcomes = outcomes[1:]
		if c.ID != x.ID {
			return fmt.Errorf("omnix: unexpected call ID at %d", i)
		}
		results[i] = encodeOutcome(x.Value, x.Error)
		if x.Error == "" && results[i].failure != "" {
			return errors.New(results[i].failure)
		}
	}
	return a.record(ctx, w, results)
}

// Status is a detached, prompt-free summary. InFlight omits tool inputs.
// Use InDoubt when the host needs original arguments for reconciliation.
type Status struct {
	Awaiting  []Receipt  `json:"awaiting_review,omitempty"`
	Revision  uint64     `json:"revision"`
	Turns     int        `json:"retained_turns"`
	Pending   bool       `json:"pending"`
	Steps     int        `json:"steps,omitempty"`
	Completed int        `json:"completed_calls,omitempty"`
	Queued    int        `json:"queued_calls,omitempty"`
	InFlight  []Receipt  `json:"in_flight,omitempty"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

func (a *Agent) Status(ctx context.Context) (Status, error) {
	if err := a.enter(ctx); err != nil {
		return Status{}, err
	}
	defer a.leave()
	s := Status{Revision: a.state.revision, Turns: len(a.state.History)}
	if w := a.state.Work; w != nil {
		s.Pending = true
		for _, p := range w.pendingReviews() {
			s.Awaiting = append(s.Awaiting, Receipt{ID: p.Call.ID, Tool: p.Call.Name})
		}
		s.Steps = w.Result.Steps
		s.Completed = len(w.Result.Calls) + len(w.Settled)
		s.Artifacts = append([]Artifact(nil), w.Result.Artifacts...)
		s.Queued = len(w.Queue) - w.InFlight
		for _, c := range w.Queue[:w.InFlight] {
			if v, ok := w.Settled[c.ID]; ok {
				s.Artifacts = append(s.Artifacts, v.Files...)
				continue
			}
			s.InFlight = append(s.InFlight, Receipt{ID: c.ID, Tool: c.Name})
		}
	}
	return s, nil
}
