package collector

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"traceagent/internal/event"
)

const maxQueued = 10000

// Queue is a directory with one file per event, named so that sorting the
// names gives the order in which events happened.
type Queue struct{ dir string }

func NewQueue(dir string) Queue { return Queue{filepath.Join(dir, "queue")} }

// Push stores an event that has already been redacted.
func (q Queue) Push(e event.Envelope) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(q.dir, fmt.Sprintf("%020d-%s.json", e.OccurredAt.UnixNano(), uuid.NewString()[:8])), b, 0o600)
}

// List returns queued file names, oldest first.
func (q Queue) List() ([]string, error) {
	ents, err := os.ReadDir(q.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Trim drops the oldest events beyond the size limit and counts them.
func (q Queue) Trim(names []string) []string {
	if n := len(names) - maxQueued; n > 0 {
		q.Remove(names[:n])
		q.addDropped(int64(n))
		return names[n:]
	}
	return names
}

func (q Queue) Read(name string) (json.RawMessage, error) {
	b, err := os.ReadFile(filepath.Join(q.dir, name))
	if err == nil && !json.Valid(b) {
		err = errors.New("damaged event file")
	}
	return b, err
}

func (q Queue) Remove(names []string) {
	for _, n := range names {
		_ = os.Remove(filepath.Join(q.dir, n))
	}
}

func (q Queue) droppedFile() string { return filepath.Join(filepath.Dir(q.dir), "dropped") }

// Dropped is the number of discarded events not yet reported to the backend.
func (q Queue) Dropped() int64 {
	b, _ := os.ReadFile(q.droppedFile())
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (q Queue) addDropped(n int64) {
	_ = writeFile(q.droppedFile(), []byte(strconv.FormatInt(max(0, q.Dropped()+n), 10)), 0o600)
}

// lock marks which process is the background agent. Its age shows whether the
// holder is alive, so a crash cannot block delivery for long.
type lock struct {
	path string
	id   string
}

const lockStale = 10 * time.Second

func lockPath(dir string) string { return filepath.Join(dir, "agent.lock") }

func lockHeld(dir string) bool {
	st, err := os.Stat(lockPath(dir))
	return err == nil && time.Since(st.ModTime()) < lockStale
}

func acquire(dir string) (*lock, bool) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false
	}
	l := &lock{lockPath(dir), fmt.Sprintf("%d-%s", os.Getpid(), uuid.NewString())}
	for range 2 {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(l.id)
			f.Close()
			return l, true
		}
		if lockHeld(dir) {
			return nil, false
		}
		_ = os.Remove(l.path)
	}
	return nil, false
}

// refresh keeps the lock alive and reports whether it is still ours.
func (l *lock) refresh() bool {
	b, err := os.ReadFile(l.path)
	if err != nil || string(b) != l.id {
		return false
	}
	now := time.Now()
	return os.Chtimes(l.path, now, now) == nil
}

func (l *lock) release() {
	if b, err := os.ReadFile(l.path); err == nil && string(b) == l.id {
		_ = os.Remove(l.path)
	}
}
