#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
SERVICE_USER="${SORTER_USER:-grafana}"

if [[ ! -f "$REPO_DIR/bin/sorter" ]]; then
  echo "error: $REPO_DIR/bin/sorter not found" >&2
  exit 1
fi
if [[ ! -f /etc/dynamic-dashboard-sorter/sorter.env ]]; then
  echo "error: create /etc/dynamic-dashboard-sorter/sorter.env first (see deploy/sorter.env.example)" >&2
  exit 1
fi
if [[ ! -f /etc/dynamic-dashboard-sorter/sorter-config.json ]]; then
  echo "error: create /etc/dynamic-dashboard-sorter/sorter-config.json first (-action generate-config)" >&2
  exit 1
fi

sudo install -m 0755 "$REPO_DIR/bin/sorter" /usr/local/bin/dynamic-dashboard-sorter
sudo chown "root:$SERVICE_USER" /etc/dynamic-dashboard-sorter
sudo chmod 1775 /etc/dynamic-dashboard-sorter
sudo chown "root:$SERVICE_USER" /etc/dynamic-dashboard-sorter/sorter.env
sudo chmod 640 /etc/dynamic-dashboard-sorter/sorter.env
sudo chown "$SERVICE_USER:$SERVICE_USER" /etc/dynamic-dashboard-sorter/sorter-config.json
sudo chmod 640 /etc/dynamic-dashboard-sorter/sorter-config.json

sudo mkdir -p /var/lib/dynamic-dashboard-sorter
sudo chown "$SERVICE_USER:$SERVICE_USER" /var/lib/dynamic-dashboard-sorter
sudo chmod 0750 /var/lib/dynamic-dashboard-sorter

sudo cp "$SCRIPT_DIR/dynamic-dashboard-sorter.service" /etc/systemd/system/dynamic-dashboard-sorter.service
sudo systemctl daemon-reload
sudo systemctl enable dynamic-dashboard-sorter.service
sudo systemctl restart dynamic-dashboard-sorter.service
sudo systemctl status dynamic-dashboard-sorter.service --no-pager
