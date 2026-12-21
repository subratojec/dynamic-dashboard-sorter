# Changelog

## 0.1.2
- Target Go `1.27.4` in `go.mod` for compatibility with Grafana's hosted `govulncheck` validator environment.

## 0.1.1
- Store plugin sorter configurations and baseline backups in Grafana plugin `jsonData` via `/api/plugins/.../settings` without host filesystem or environment variable access.
- Enforce strict TLS verification (remove `InsecureSkipVerify`) and update Go toolchain to `1.27.5`.

## 0.1.0
- Initial release of Dynamic Dashboard Sorter (`subrato-dashboardsorter-app`).
- Supports Dashboard v2 (`TabsLayout` / `RowsLayout`) whole-row sorting and classic 24-column grid sorting.
- Prometheus health evaluator with Critical -> Warning -> Healthy -> No-data priority and automatic baseline recovery.
- Persistent scheduler state, Admin RBAC route protection, dry-run mode, and backup/restore.
