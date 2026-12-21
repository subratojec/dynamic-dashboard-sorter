# Contributing to Dynamic Dashboard Sorter

Thank you for contributing! This document covers local development, testing, multi-platform builds, and Grafana plugin validation.

## Prerequisites

- **Node.js** `>= 24.5`
- **Go** `>= 1.27`
- **Mage** (`go install github.com/magefile/mage@latest`)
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
mage -v buildAll
```

`mage -v buildAll` compiles all supported OS/architecture backend binaries and generates `dist/go_plugin_build_manifest`.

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
