package sorter

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

// Logger receives structured scheduler events without exposing secrets.
type Logger interface {
	Info(msg string, kv ...any)
	Error(msg string, kv ...any)
}

// SchedulerState reports live status for one scheduled dashboard.
type SchedulerState struct {
	UID        string       `json:"uid"`
	Running    bool         `json:"running"`
	Interval   string       `json:"interval"`
	DryRun     bool         `json:"dryRun"`
	LastRunAt  *time.Time   `json:"lastRunAt,omitempty"`
	LastReport *CycleReport `json:"lastReport,omitempty"`
	LastError  string       `json:"lastError,omitempty"`
}

type jobEntry struct {
	cfgMu    sync.RWMutex
	cfg      health.DashboardSortConfig
	interval time.Duration
	cancel   context.CancelFunc
	inFlight atomic.Bool
	done     chan struct{}
}

// SchedulerManager ensures at most one active 30-second sorter loop runs per dashboard UID.
type SchedulerManager struct {
	updater    *dashboard.SafeUpdater
	prom       *health.PrometheusClient
	logger     Logger
	configSync func(health.DashboardSortConfig) error

	mu     sync.Mutex
	jobs   map[string]*jobEntry
	states map[string]SchedulerState
}

// SetConfigSyncer registers a callback invoked when a dashboard config is updated by row auto-discovery.
func (m *SchedulerManager) SetConfigSyncer(fn func(health.DashboardSortConfig) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configSync = fn
}

// NewSchedulerManager creates a SchedulerManager.
func NewSchedulerManager(updater *dashboard.SafeUpdater, prom *health.PrometheusClient, logger Logger) *SchedulerManager {
	return &SchedulerManager{
		updater: updater,
		prom:    prom,
		logger:  logger,
		jobs:    make(map[string]*jobEntry),
		states:  make(map[string]SchedulerState),
	}
}

// Start launches (or replaces) the single active scheduler loop for cfg.UID.
func (m *SchedulerManager) Start(parentCtx context.Context, cfg health.DashboardSortConfig) error {
	if cfg.UID == "" {
		return fmt.Errorf("dashboard UID is required")
	}

	// Stop any existing scheduler for this UID before starting a fresh one.
	m.Stop(cfg.UID)

	intervalSec := cfg.IntervalSeconds
	if intervalSec <= 0 {
		intervalSec = 30
	}
	interval := time.Duration(intervalSec) * time.Second
	cfg.Enabled = true

	ctx, cancel := context.WithCancel(parentCtx)
	entry := &jobEntry{
		cfg:      cfg,
		interval: interval,
		cancel:   cancel,
		done:     make(chan struct{}),
	}

	m.mu.Lock()
	m.jobs[cfg.UID] = entry
	m.states[cfg.UID] = SchedulerState{
		UID:      cfg.UID,
		Running:  true,
		Interval: interval.String(),
		DryRun:   cfg.DryRun,
	}
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("scheduler started", "uid", cfg.UID, "interval", interval.String(), "dryRun", cfg.DryRun)
	}

	go m.loop(ctx, entry)
	return nil
}

// Stop cancels and waits for the active scheduler loop for uid, if running.
func (m *SchedulerManager) Stop(uid string) {
	m.mu.Lock()
	entry, ok := m.jobs[uid]
	if ok {
		delete(m.jobs, uid)
		st := m.states[uid]
		st.Running = false
		m.states[uid] = st
	}
	m.mu.Unlock()

	if ok {
		entry.cancel()
		<-entry.done
		if m.logger != nil {
			m.logger.Info("scheduler stopped", "uid", uid)
		}
	}
}

// StopAll stops every active dashboard scheduler cleanly.
func (m *SchedulerManager) StopAll() {
	m.mu.Lock()
	uids := make([]string, 0, len(m.jobs))
	for uid := range m.jobs {
		uids = append(uids, uid)
	}
	m.mu.Unlock()

	for _, uid := range uids {
		m.Stop(uid)
	}
}

// Status returns the current scheduler state for uid.
func (m *SchedulerManager) Status(uid string) (SchedulerState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.states[uid]
	return st, ok
}

// ListStates returns all known scheduler states.
func (m *SchedulerManager) ListStates() []SchedulerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SchedulerState, 0, len(m.states))
	for _, st := range m.states {
		out = append(out, st)
	}
	return out
}

func (m *SchedulerManager) loop(ctx context.Context, entry *jobEntry) {
	defer close(entry.done)

	// Run an immediate initial cycle, then repeat on ticker.
	m.runTick(ctx, entry)

	ticker := time.NewTicker(entry.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runTick(ctx, entry)
		}
	}
}

func (m *SchedulerManager) runTick(ctx context.Context, entry *jobEntry) {
	if ctx.Err() != nil {
		return
	}
	// Protect against overlapping executions if a previous cycle is still running.
	if !entry.inFlight.CompareAndSwap(false, true) {
		if m.logger != nil {
			m.logger.Info("skipping overlapping tick", "uid", entry.cfg.UID)
		}
		return
	}
	defer entry.inFlight.Store(false)

	entry.cfgMu.RLock()
	currentCfg := entry.cfg
	entry.cfgMu.RUnlock()

	tickCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	report, err := RunOnceWithSync(tickCtx, m.updater, m.prom, currentCfg, func(updated health.DashboardSortConfig) error {
		entry.cfgMu.Lock()
		entry.cfg = updated
		entry.cfgMu.Unlock()

		m.mu.Lock()
		syncFn := m.configSync
		m.mu.Unlock()
		if syncFn != nil {
			return syncFn(updated)
		}
		return nil
	})
	now := time.Now().UTC()

	m.mu.Lock()
	st := m.states[currentCfg.UID]
	st.LastRunAt = &now
	st.LastReport = report
	if err != nil {
		st.LastError = err.Error()
	} else {
		st.LastError = ""
	}
	m.states[currentCfg.UID] = st
	m.mu.Unlock()

	if m.logger != nil {
		if report != nil && len(report.DiscoveredRows) > 0 {
			m.logger.Info("auto-discovered new dashboard rows and updated config",
				"uid", currentCfg.UID,
				"rows", report.DiscoveredRows,
			)
		}
		if err != nil {
			m.logger.Error("scheduler cycle failed", "uid", currentCfg.UID, "error", err.Error())
		} else if report != nil {
			m.logger.Info("scheduler cycle completed",
				"uid", currentCfg.UID,
				"schema", report.SchemaKind,
				"changed", report.Changed,
				"skipped", report.Skipped,
				"reason", report.Reason,
			)
		}
	}
}
