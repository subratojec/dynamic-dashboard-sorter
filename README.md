# Dynamic Dashboard Sorter

Automatically surface failing services and unhealthy infrastructure panels to the top of your Grafana dashboards, and automatically restore your original dashboard layout once issues resolve.

## Features

- **Dashboard v2 (`TabsLayout` -> `RowsLayout` -> `GridLayout`) whole-row sorting** via `dashboard.grafana.app/v2`.
- **Classic 24-column grid panel-level sorting** via `dashboard.grafana.app/v1` and legacy `/api/dashboards/db`.
- **Prometheus health evaluation** with severity priority (`Critical` -> `Warning` -> `Healthy` -> `No Data`).
- **Automatic recovery to original layout** — baseline row/panel order is preserved across saves and restarts so healthy rows move back to their exact original positions.
- **Auto-discovery of newly edited rows** — new rows added in the Grafana UI are detected and added to sorting without manual reconfiguration.
- **Safety protections:**
  - Strict layout-only mutation (panel queries, alert rules, datasources, and IDs are never modified).
  - Prometheus outage guard (skips writes if Prometheus is unreachable).
  - Optimistic concurrency (`resourceVersion` / `version`) with conflict retries and per-dashboard locking.
  - Persistent baseline backups and one-click restore.
  - Dry-run preview before enabling live scheduling.

## Configuration

1. Open **Administration -> Plugins and data -> Plugins**, select **Dynamic Dashboard Sorter**, and enable it.
2. In the **Configuration** tab, configure:
   - **Grafana Base URL**: URL reachable from the Grafana backend process (e.g. `http://localhost:3000`).
   - **Prometheus Base URL**: Prometheus HTTP API base URL (e.g. `http://prometheus:9090`).
   - **Service Account Token**: Grafana Service Account token with permissions to read and update target dashboards (stored encrypted in Grafana `secureJsonData`).
   - **API Mode**: `resource-v2` (Tabs & Rows), `resource-v1` (Classic), `auto`, or `legacy`.
   - **Default State Directory** *(optional)*: Writable folder inside Grafana for persisting rules and baseline backups (e.g. `/var/lib/grafana/dynamic-dashboard-sorter`).
3. Click **Save & Enable**, then open **Dynamic Dashboard Sorter** from the left navigation (`/a/subrato-dashboardsorter-app`).

## Usage

1. Enter a **Dashboard UID** and click **Auto-Generate Rules** to extract Prometheus checks from existing panels and save the initial baseline order.
2. Review pinned rows or thresholds and click **Run Dry-Run** to inspect the evaluated health status (`critical`, `warning`, `healthy`, `nodata`) and proposed ordering without modifying the dashboard.
3. Click **Start 30s Scheduler** to enable automatic reordering on a 30-second cycle, or **Restore Baseline** at any time to revert to the saved original layout.

## Documentation & Source

- Source repository & issue tracker: [github.com/subratojec/dynamic-dashboard-sorter](https://github.com/subratojec/dynamic-dashboard-sorter)
- Developer build, test, and standalone CLI instructions: see [CONTRIBUTING.md](https://github.com/subratojec/dynamic-dashboard-sorter/blob/main/CONTRIBUTING.md).

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](https://github.com/subratojec/dynamic-dashboard-sorter/blob/main/LICENSE).
