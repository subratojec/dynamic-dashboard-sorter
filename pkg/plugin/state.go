package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

// StateStore persists plugin dashboard sorter configs and baseline backups across Grafana restarts.
type StateStore struct {
	mu  sync.Mutex
	dir string
}

// NewStateStore creates or opens a persistent directory for plugin configs and baseline backups.
func NewStateStore(dir string) (*StateStore, error) {
	resolved := resolveStateDir(dir)
	if err := os.MkdirAll(resolved, 0o750); err != nil {
		return nil, fmt.Errorf("create state dir %s: %w", resolved, err)
	}
	return &StateStore{dir: resolved}, nil
}

// Dir returns the resolved persistent directory path.
func (s *StateStore) Dir() string {
	return s.dir
}

func resolveStateDir(configured string) string {
	if v := strings.TrimSpace(configured); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("SORTER_STATE_DIR")); v != "" {
		return v
	}
	// Inside official Grafana Docker containers, /var/lib/grafana is the persistent volume.
	if info, err := os.Stat("/var/lib/grafana"); err == nil && info.IsDir() {
		return "/var/lib/grafana/dynamic-dashboard-sorter"
	}
	return filepath.Join(os.TempDir(), "dynamic-dashboard-sorter")
}

func (s *StateStore) configsPath() string {
	return filepath.Join(s.dir, "configs.json")
}

func (s *StateStore) backupPath(uid string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, uid)
	return filepath.Join(s.dir, fmt.Sprintf("backup-%s.json", safe))
}

// LoadConfigs reads persisted dashboard sort configurations (returns empty slice if none saved yet).
func (s *StateStore) LoadConfigs() ([]health.DashboardSortConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.configsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var list []health.DashboardSortConfig
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode %s: %w", s.configsPath(), err)
	}
	return list, nil
}

// UpsertConfig adds or updates one DashboardSortConfig atomically in configs.json.
func (s *StateStore) UpsertConfig(cfg health.DashboardSortConfig) error {
	if strings.TrimSpace(cfg.UID) == "" {
		return errors.New("dashboard UID is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var list []health.DashboardSortConfig
	if raw, err := os.ReadFile(s.configsPath()); err == nil {
		if err := json.Unmarshal(raw, &list); err != nil {
			return fmt.Errorf("decode %s: %w", s.configsPath(), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	replaced := false
	for i := range list {
		if list[i].UID == cfg.UID {
			list[i] = cfg
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, cfg)
	}

	return s.writeAtomicJSON(s.configsPath(), list)
}

// SetEnabled updates the enabled flag for uid in configs.json if present.
func (s *StateStore) SetEnabled(uid string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.configsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []health.DashboardSortConfig
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	changed := false
	for i := range list {
		if list[i].UID == uid {
			list[i].Enabled = enabled
			changed = true
			break
		}
	}
	if !changed {
		return nil
	}
	return s.writeAtomicJSON(s.configsPath(), list)
}

// SaveBackupIfMissing writes snap.RawDocument to backup-<uid>.json once without overwriting existing baselines.
func (s *StateStore) SaveBackupIfMissing(snap *dashboard.DashboardSnapshot) error {
	if snap == nil || snap.UID == "" || snap.RawDocument == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.backupPath(snap.UID)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.writeAtomicJSON(path, snap.RawDocument)
}

// LoadAllBackups loads all persisted backup-*.json baselines into store on plugin startup.
func (s *StateStore) LoadAllBackups(store *dashboard.BackupStore) (int, error) {
	if store == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	loaded := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "backup-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		uid := strings.TrimSuffix(strings.TrimPrefix(name, "backup-"), ".json")
		if uid == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			continue
		}
		if err := store.LoadBackupJSON(uid, raw); err == nil {
			loaded++
		}
	}
	return loaded, nil
}

func (s *StateStore) writeAtomicJSON(targetPath string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o640); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
