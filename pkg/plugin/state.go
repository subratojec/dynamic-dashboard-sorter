package plugin

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

// PersistFunc saves updated sorter configurations and baseline backups via Grafana's plugin settings API.
type PersistFunc func(configs []health.DashboardSortConfig, backups map[string]json.RawMessage) error

// StateStore maintains plugin dashboard sorter configs and baseline backups in memory
// and persists changes through Grafana's plugin jsonData API without accessing the host filesystem.
type StateStore struct {
	mu      sync.Mutex
	configs []health.DashboardSortConfig
	backups map[string]json.RawMessage
	persist PersistFunc
}

// NewStateStore initializes an in-memory StateStore from Grafana plugin jsonData with optional API persistence.
func NewStateStore(initialConfigs []health.DashboardSortConfig, initialBackups map[string]json.RawMessage, persist PersistFunc) *StateStore {
	configs := slices.Clone(initialConfigs)
	backups := make(map[string]json.RawMessage, len(initialBackups))
	for uid, raw := range initialBackups {
		if uid == "" || len(raw) == 0 {
			continue
		}
		backups[uid] = slices.Clone(raw)
	}
	return &StateStore{
		configs: configs,
		backups: backups,
		persist: persist,
	}
}

// LoadConfigs returns a snapshot copy of saved dashboard sort configurations.
func (s *StateStore) LoadConfigs() []health.DashboardSortConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.configs)
}

// UpsertConfig inserts or updates one DashboardSortConfig and persists if changed.
func (s *StateStore) UpsertConfig(cfg health.DashboardSortConfig) error {
	if strings.TrimSpace(cfg.UID) == "" {
		return errors.New("dashboard UID is required")
	}

	s.mu.Lock()
	replaced := false
	for i := range s.configs {
		if s.configs[i].UID == cfg.UID {
			if reflect.DeepEqual(s.configs[i], cfg) {
				s.mu.Unlock()
				return nil
			}
			s.configs[i] = cfg
			replaced = true
			break
		}
	}
	if !replaced {
		s.configs = append(s.configs, cfg)
	}
	snapConfigs, snapBackups := s.snapshotLocked()
	persist := s.persist
	s.mu.Unlock()

	if persist != nil {
		return persist(snapConfigs, snapBackups)
	}
	return nil
}

// SetEnabled updates the enabled flag for uid if present and persists if changed.
func (s *StateStore) SetEnabled(uid string, enabled bool) error {
	s.mu.Lock()
	changed := false
	for i := range s.configs {
		if s.configs[i].UID == uid {
			if s.configs[i].Enabled == enabled {
				s.mu.Unlock()
				return nil
			}
			s.configs[i].Enabled = enabled
			changed = true
			break
		}
	}
	if !changed {
		s.mu.Unlock()
		return nil
	}
	snapConfigs, snapBackups := s.snapshotLocked()
	persist := s.persist
	s.mu.Unlock()

	if persist != nil {
		return persist(snapConfigs, snapBackups)
	}
	return nil
}

// SaveBackupIfMissing captures snap.RawDocument once without overwriting existing baselines.
func (s *StateStore) SaveBackupIfMissing(snap *dashboard.DashboardSnapshot) error {
	if snap == nil || snap.UID == "" || snap.RawDocument == nil {
		return nil
	}
	raw, err := json.Marshal(snap.RawDocument)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if _, exists := s.backups[snap.UID]; exists {
		s.mu.Unlock()
		return nil
	}
	s.backups[snap.UID] = raw
	snapConfigs, snapBackups := s.snapshotLocked()
	persist := s.persist
	s.mu.Unlock()

	if persist != nil {
		return persist(snapConfigs, snapBackups)
	}
	return nil
}

// LoadAllBackups populates BackupStore with all persisted baseline backups.
func (s *StateStore) LoadAllBackups(store *dashboard.BackupStore) int {
	if store == nil {
		return 0
	}
	s.mu.Lock()
	snapshot := make(map[string]json.RawMessage, len(s.backups))
	maps.Copy(snapshot, s.backups)
	s.mu.Unlock()

	loaded := 0
	for uid, raw := range snapshot {
		if uid == "" || len(raw) == 0 {
			continue
		}
		if err := store.LoadBackupJSON(uid, raw); err == nil {
			loaded++
		}
	}
	return loaded
}

func (s *StateStore) snapshotLocked() ([]health.DashboardSortConfig, map[string]json.RawMessage) {
	configs := slices.Clone(s.configs)
	backups := make(map[string]json.RawMessage, len(s.backups))
	for k, v := range s.backups {
		backups[k] = slices.Clone(v)
	}
	return configs, backups
}
