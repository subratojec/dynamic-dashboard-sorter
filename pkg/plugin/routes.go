package plugin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/sorter"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/backend/resource/httpadapter"
)

func (a *App) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /status", a.requireAdmin(a.handleStatus))
	mux.HandleFunc("GET /dashboards/inspect", a.requireAdmin(a.handleInspect))
	mux.HandleFunc("POST /dashboards/move", a.requireAdmin(a.handleMove))
	mux.HandleFunc("POST /dashboards/restore", a.requireAdmin(a.handleRestore))
	mux.HandleFunc("POST /sorter/generate-config", a.requireAdmin(a.handleGenerateConfig))
	mux.HandleFunc("POST /sorter/run-once", a.requireAdmin(a.handleRunOnce))
	mux.HandleFunc("POST /sorter/start", a.requireAdmin(a.handleStartScheduler))
	mux.HandleFunc("POST /sorter/stop", a.requireAdmin(a.handleStopScheduler))
	mux.HandleFunc("GET /sorter/status", a.requireAdmin(a.handleSchedulerStatus))
}

func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pCtx := httpadapter.PluginConfigFromContext(r.Context())
		if pCtx.User == nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if pCtx.User.Role != "Admin" {
			writeError(w, http.StatusForbidden, "Grafana Admin role required")
			return
		}
		next(w, r)
	}
}

func (a *App) handleStatus(w http.ResponseWriter, _ *http.Request) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stateDir := ""
	if a.state != nil {
		stateDir = a.state.Dir()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ready":         a.initErr == nil && a.updater != nil,
		"hasToken":      a.hasToken,
		"grafanaUrl":    a.settings.GrafanaURL,
		"prometheusUrl": a.settings.PrometheusURL,
		"namespace":     a.settings.Namespace,
		"apiMode":       a.settings.APIMode,
		"stateDir":      stateDir,
	})
}

func (a *App) handleInspect(w http.ResponseWriter, r *http.Request) {
	if a.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "dashboard client is not initialized")
		return
	}
	uid := strings.TrimSpace(r.URL.Query().Get("uid"))
	if uid == "" {
		writeError(w, http.StatusBadRequest, "missing uid query parameter")
		return
	}

	snap, err := a.updater.Inspect(r.Context(), uid)
	if err != nil {
		log.DefaultLogger.Error("inspect dashboard failed", "uid", uid, "error", err)
		writeMappedError(w, err)
		return
	}

	_, hasBackup := a.backups.Get(uid)
	resp := map[string]any{
		"uid":             snap.UID,
		"title":           snap.Title,
		"folderUid":       snap.FolderUID,
		"namespace":       snap.Namespace,
		"apiMode":         snap.APIMode,
		"version":         snap.Version,
		"resourceVersion": snap.ResourceVersion,
		"hasBackup":       hasBackup,
		"panels":          snap.Panels,
		"schemaKind":      "classic",
	}

	if dashboard.IsV2Snapshot(snap) {
		resp["schemaKind"] = "v2"
		if st, err := dashboard.ExtractV2Structure(snap); err == nil {
			resp["v2"] = st
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleMove(w http.ResponseWriter, r *http.Request) {
	if a.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "dashboard client is not initialized")
		return
	}

	var req dashboard.MoveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if !req.DryRun {
		_ = a.ensureDiskBackup(r.Context(), strings.TrimSpace(req.UID))
	}

	res, err := a.updater.MovePanel(r.Context(), req)
	if err != nil {
		log.DefaultLogger.Error("move panel failed", "uid", req.UID, "panelId", req.PanelID, "dryRun", req.DryRun, "error", err)
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleRestore(w http.ResponseWriter, r *http.Request) {
	if a.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "dashboard client is not initialized")
		return
	}

	var body struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}

	res, err := a.updater.RestoreBackup(r.Context(), strings.TrimSpace(body.UID))
	if err != nil {
		log.DefaultLogger.Error("restore backup failed", "uid", body.UID, "error", err)
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleGenerateConfig(w http.ResponseWriter, r *http.Request) {
	if a.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "dashboard client is not initialized")
		return
	}

	var body struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	uid := strings.TrimSpace(body.UID)
	snap, err := a.updater.Inspect(r.Context(), uid)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	if !dashboard.IsV2Snapshot(snap) {
		writeError(w, http.StatusBadRequest, "auto config generation currently supports Dashboard v2")
		return
	}
	st, err := dashboard.ExtractV2Structure(snap)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := health.GenerateV2DashboardConfig(uid, snap.APIMode, st)
	writeJSON(w, http.StatusOK, cfg)
}

func (a *App) handleRunOnce(w http.ResponseWriter, r *http.Request) {
	if a.updater == nil || a.prom == nil {
		writeError(w, http.StatusServiceUnavailable, "dashboard or prometheus client is not initialized")
		return
	}
	var cfg health.DashboardSortConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid sorter config JSON")
		return
	}
	if !cfg.DryRun {
		_ = a.ensureDiskBackup(r.Context(), strings.TrimSpace(cfg.UID))
	}
	rep, err := sorter.RunOnceWithSync(r.Context(), a.updater, a.prom, cfg, func(updated health.DashboardSortConfig) error {
		if a.state != nil {
			return a.state.UpsertConfig(updated)
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (a *App) handleStartScheduler(w http.ResponseWriter, r *http.Request) {
	if a.scheduler == nil {
		writeError(w, http.StatusServiceUnavailable, "scheduler is not initialized")
		return
	}
	var cfg health.DashboardSortConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid sorter config JSON")
		return
	}
	cfg.Enabled = true
	if cfg.AutoDiscoverRows == nil {
		auto := true
		cfg.AutoDiscoverRows = &auto
	}
	if !cfg.DryRun {
		if err := a.ensureDiskBackup(r.Context(), strings.TrimSpace(cfg.UID)); err != nil {
			writeMappedError(w, err)
			return
		}
	}
	if a.state != nil {
		if err := a.state.UpsertConfig(cfg); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := a.scheduler.Start(a.rootCtx, cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, _ := a.scheduler.Status(cfg.UID)
	writeJSON(w, http.StatusOK, st)
}

func (a *App) handleStopScheduler(w http.ResponseWriter, r *http.Request) {
	if a.scheduler == nil {
		writeError(w, http.StatusServiceUnavailable, "scheduler is not initialized")
		return
	}
	var body struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	uid := strings.TrimSpace(body.UID)
	a.scheduler.Stop(uid)
	if a.state != nil {
		_ = a.state.SetEnabled(uid, false)
	}
	st, _ := a.scheduler.Status(uid)
	writeJSON(w, http.StatusOK, st)
}

func (a *App) handleSchedulerStatus(w http.ResponseWriter, _ *http.Request) {
	if a.scheduler == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	writeJSON(w, http.StatusOK, a.scheduler.ListStates())
}

func writeMappedError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dashboard.ErrDashboardNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, dashboard.ErrVersionConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
