package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// spaceMargin stays free on top of every transfer so a model never fills the disk completely.
const spaceMargin = 2 << 30

const (
	stalePartAge = 7 * 24 * time.Hour // an older download remainder is not worth resuming
	freshFileAge = 24 * time.Hour     // a younger model file may belong to a transfer that is just finishing
)

var modelFileName = regexp.MustCompile(`^([0-9a-f]{64})(\.gguf|\.mmproj\.gguf|\.gguf\.ok)$`)

// modelStore is what all managers of one private model folder share: running transfers (for the free-space check)
// and which models the slots use (so the folder can be cleaned up without deleting another slot's model).
type modelStore struct {
	dir  string
	once sync.Once

	mu       sync.Mutex
	managers map[*ModelManager]bool // registered manager -> has recorded the model it uses
	inflight map[*ModelManager]int64
}

var (
	storesMu sync.Mutex
	stores   = map[string]*modelStore{}
)

func storeFor(dir string) *modelStore {
	storesMu.Lock()
	defer storesMu.Unlock()
	key := filepath.Clean(dir)
	if stores[key] == nil {
		stores[key] = &modelStore{dir: key, managers: map[*ModelManager]bool{}, inflight: map[*ModelManager]int64{}}
	}
	return stores[key]
}

func (s *modelStore) register(m *ModelManager) {
	s.mu.Lock()
	s.managers[m] = false
	s.mu.Unlock()
}

func (s *modelStore) unregister(m *ModelManager) {
	s.mu.Lock()
	delete(s.managers, m)
	delete(s.inflight, m)
	s.mu.Unlock()
}

// setInflight records how many bytes m still has to write (0 = none).
func (s *modelStore) setInflight(m *ModelManager, remaining int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if remaining > 0 {
		s.inflight[m] = remaining
	} else {
		delete(s.inflight, m)
	}
}

// spaceLeft is the free space of the model folder after the margin and the bytes other transfers of this agent still need.
func (m *ModelManager) spaceLeft() (uint64, error) {
	free, err := freeSpace(m.dir)
	if err != nil {
		return 0, err
	}
	need := uint64(spaceMargin)
	m.store.mu.Lock()
	for o, n := range m.store.inflight {
		if o != m {
			need += uint64(n)
		}
	}
	m.store.mu.Unlock()
	return saturatingSub(free, need), nil
}

// cleanup removes what an interrupted run left behind; it runs once per folder before any transfer starts.
func (s *modelStore) cleanup() {
	s.once.Do(func() {
		parts, _ := filepath.Glob(filepath.Join(s.dir, "*.part"))
		for _, p := range parts {
			// Copy remainders are never resumed; download remainders are, unless they are ancient.
			if info, err := os.Stat(p); err == nil && (strings.HasPrefix(filepath.Base(p), "local-") ||
				time.Since(info.ModTime()) > stalePartAge) {
				_ = os.Remove(p)
			}
		}
	})
}

// keepPath holds slot -> {current, previous} model hash; the previous model stays for a quick rollback.
func (s *modelStore) keepPath() string { return filepath.Join(s.dir, "keep.json") }

func (s *modelStore) readKeep() map[int][2]string {
	keep := map[int][2]string{}
	if b, err := os.ReadFile(s.keepPath()); err == nil {
		_ = json.Unmarshal(b, &keep)
	}
	return keep
}

// noteUsed records that m runs model sha and, once every manager of the folder has done so, deletes the model files
// no slot uses any more. Waiting for all managers keeps a slot that has not planned yet from losing its model.
func (s *modelStore) noteUsed(m *ModelManager, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.managers[m] = true
	keep := s.readKeep()
	if cur := keep[m.slot]; cur[0] != sha {
		keep[m.slot] = [2]string{sha, cur[0]}
		if b, err := json.Marshal(keep); err == nil {
			tmp := s.keepPath() + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, s.keepPath()) != nil {
				_ = os.Remove(tmp)
			}
		}
	}
	for _, ready := range s.managers {
		if !ready {
			return
		}
	}
	used := map[string]bool{}
	for _, pair := range keep {
		used[pair[0]], used[pair[1]] = true, true
	}
	entries, _ := os.ReadDir(s.dir)
	for _, e := range entries {
		g := modelFileName.FindStringSubmatch(e.Name())
		if g == nil || used[g[1]] {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > freshFileAge {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

func markerContent(size int64, mtime time.Time) string {
	return fmt.Sprintf("%d %d\n", size, mtime.UnixNano())
}

// verifiedCopy trusts a copy from its marker "<sha>.gguf.ok": size and mtime of the copy, written only after the
// copy was synced, hashed and checked, so a torn file after a power loss does not match. Rehashing 17 GB at every
// start would take minutes.
func verifiedCopy(dest string, size int64) bool {
	info, err := os.Stat(dest)
	if err != nil || info.Size() != size {
		return false
	}
	b, err := os.ReadFile(dest + ".ok")
	return err == nil && string(b) == markerContent(info.Size(), info.ModTime())
}

func writeMarker(dest string) error {
	info, err := os.Stat(dest)
	if err != nil {
		return err
	}
	tmp := dest + ".ok.tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = f.WriteString(markerContent(info.Size(), info.ModTime()))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, dest+".ok")
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(dest))
}
