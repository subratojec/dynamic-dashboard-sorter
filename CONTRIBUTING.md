# Contributing to Dynamic Dashboard Sorter

Thank you for contributing! This document covers local development, testing, multi-platform builds, and Grafana plugin validation.

## Prerequisites

- **Node.js** `>= 20` (Node `>= 24.15` recommended for `@grafana/sign-plugin`)
- **Go** `>= 1.22`
- **Docker** (optional, for local Grafana test instance)

## Local Development

### 1. Install dependencies & typecheck
```bash
npm install
npm run typecheck
```

### 2. Run Go unit tests & vet
```bash
go vet ./pkg/... ./cmd/...
go test -count=1 -v ./pkg/... ./cmd/...
```

### 3. Build frontend & backend into `dist/`
```bash
npm run build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_linux_amd64 ./pkg
```

For multi-platform releases (Linux, macOS, Windows on `amd64`/`arm64`):
```bash
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_linux_amd64 ./pkg
GOOS=linux   GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_linux_arm64 ./pkg
GOOS=darwin  GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_darwin_amd64 ./pkg
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_darwin_arm64 ./pkg
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-w -s" -o dist/gpx_subrato_dashboardsorter_windows_amd64.exe ./pkg
chmod +x dist/gpx_subrato_dashboardsorter_*
```

## Testing Locally with Docker

```bash
docker compose up -d
```

Grafana starts on `http://localhost:3002` with `dist/` mounted into `/var/lib/grafana/plugins/`.

## Packaging & Validation

1. Copy `dist/` into a folder named cleanly after the plugin `id` in `dist/plugin.json` and zip it:
   ```bash
   PLUGIN_ID=$(node -p "require('./dist/plugin.json').id")
   PLUGIN_VER=$(node -p "require('./dist/plugin.json').info.version")
   mkdir -p release-tmp && rm -rf "release-tmp/$PLUGIN_ID"
   cp -R dist "release-tmp/$PLUGIN_ID"
   (cd release-tmp && zip -qr "../${PLUGIN_ID}-${PLUGIN_VER}.zip" "$PLUGIN_ID")
   ```
2. Validate against Grafana's catalog checks:
   ```bash
   npx @grafana/plugin-validator@latest -sourceCodeUri file://. "./${PLUGIN_ID}-${PLUGIN_VER}.zip"
   ```
