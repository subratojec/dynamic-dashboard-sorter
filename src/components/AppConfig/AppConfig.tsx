import React, { useState } from 'react';
import { AppPluginMeta, PluginConfigPageProps, SelectableValue } from '@grafana/data';
import { getBackendSrv, locationService } from '@grafana/runtime';
import { Alert, Button, Field, Input, SecretInput, Select, Switch } from '@grafana/ui';
import { APIMode, AppPluginSettings } from '../../types/dashboard';

export interface AppConfigProps extends PluginConfigPageProps<AppPluginMeta<AppPluginSettings>> {}

const API_MODE_OPTIONS: Array<SelectableValue<APIMode>> = [
  { label: 'Resource API v2 (/apis/dashboard.grafana.app/v2 — Tabs & Rows)', value: 'resource-v2' },
  { label: 'Resource API v1 (/apis/dashboard.grafana.app/v1 — Classic)', value: 'resource-v1' },
  { label: 'Auto (Resource v1 -> v1beta1 -> Legacy)', value: 'auto' },
  { label: 'Legacy HTTP API (/api/dashboards/db)', value: 'legacy' },
];

export const AppConfig: React.FC<AppConfigProps> = ({ plugin }) => {
  const { meta } = plugin;
  const jsonData = meta.jsonData ?? {};

  const [grafanaUrl, setGrafanaUrl] = useState<string>(jsonData.grafanaUrl ?? 'http://localhost:3000');
  const [prometheusUrl, setPrometheusUrl] = useState<string>(jsonData.prometheusUrl ?? 'http://localhost:9090');
  const [namespace, setNamespace] = useState<string>(jsonData.namespace ?? 'default');
  const [apiMode, setApiMode] = useState<APIMode>(jsonData.apiMode ?? 'resource-v2');
  const [stateDir, setStateDir] = useState<string>(jsonData.stateDir ?? '');
  const [insecureSkipVerify, setInsecureSkipVerify] = useState<boolean>(Boolean(jsonData.insecureSkipVerify));

  const [tokenConfigured, setTokenConfigured] = useState<boolean>(
    Boolean(meta.secureJsonFields?.serviceAccountToken)
  );
  const [serviceAccountToken, setServiceAccountToken] = useState<string>('');
  const [saving, setSaving] = useState<boolean>(false);
  const [error, setError] = useState<string | null>(null);
  const [savedMsg, setSavedMsg] = useState<string | null>(null);

  const onSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError(null);
    setSavedMsg(null);

    try {
      const payload: Record<string, unknown> = {
        enabled: true,
        pinned: true,
        jsonData: {
          grafanaUrl: grafanaUrl.trim(),
          prometheusUrl: prometheusUrl.trim(),
          namespace: namespace.trim() || 'default',
          apiMode,
          stateDir: stateDir.trim(),
          insecureSkipVerify,
        },
      };

      if (!tokenConfigured && serviceAccountToken.trim()) {
        payload.secureJsonData = {
          serviceAccountToken: serviceAccountToken.trim(),
        };
      }

      await getBackendSrv().post(`/api/plugins/${meta.id}/settings`, payload);
      if (!tokenConfigured && serviceAccountToken.trim()) {
        setTokenConfigured(true);
        setServiceAccountToken('');
      }
      setSavedMsg('Plugin configuration saved. Token is stored in backend secure storage.');
      locationService.reload();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save plugin configuration');
    } finally {
      setSaving(false);
    }
  };

  return (
    <form onSubmit={onSave} style={{ maxWidth: 640 }}>
      {error && (
        <Alert title="Configuration error" severity="error">
          {error}
        </Alert>
      )}
      {savedMsg && (
        <Alert title="Saved" severity="success">
          {savedMsg}
        </Alert>
      )}

      <Field
        label="Grafana Base URL"
        description="URL used by the Go backend inside the Grafana container (for local Docker, http://localhost:3000)."
      >
        <Input
          value={grafanaUrl}
          onChange={(e) => setGrafanaUrl(e.currentTarget.value)}
          placeholder="http://localhost:3000"
        />
      </Field>

      <Field
        label="Prometheus Base URL"
        description="Prometheus HTTP API URL reachable from the Grafana container (e.g. http://prometheus:9090 or http://172.17.0.1:9090)."
      >
        <Input
          value={prometheusUrl}
          onChange={(e) => setPrometheusUrl(e.currentTarget.value)}
          placeholder="http://localhost:9090"
        />
      </Field>

      <Field
        label="Service Account Token"
        description="Encrypted in Grafana secureJsonData; never exposed to React or browser storage."
      >
        <SecretInput
          isConfigured={tokenConfigured}
          value={serviceAccountToken}
          placeholder="glsa_..."
          onReset={() => {
            setTokenConfigured(false);
            setServiceAccountToken('');
          }}
          onChange={(e) => setServiceAccountToken(e.currentTarget.value)}
        />
      </Field>

      <Field label="Dashboard API Mode" description="Select resource-v2 for Tabs/Rows dashboards or resource-v1 for classic dashboards.">
        <Select
          options={API_MODE_OPTIONS}
          value={API_MODE_OPTIONS.find((o) => o.value === apiMode) ?? API_MODE_OPTIONS[0]}
          onChange={(opt) => setApiMode((opt.value as APIMode) ?? 'resource-v2')}
        />
      </Field>

      <Field label="Resource Namespace" description="Used by the dashboard.grafana.app Resource API (usually 'default').">
        <Input
          value={namespace}
          onChange={(e) => setNamespace(e.currentTarget.value)}
          placeholder="default"
        />
      </Field>

      <Field
        label="Persistent State Directory (optional)"
        description="Defaults to /var/lib/grafana/dynamic-dashboard-sorter when writable so schedules and backups survive restarts."
      >
        <Input
          value={stateDir}
          onChange={(e) => setStateDir(e.currentTarget.value)}
          placeholder="/var/lib/grafana/dynamic-dashboard-sorter"
        />
      </Field>

      <Field label="Skip TLS Verify (dev only)" description="Only enable for self-signed TLS test instances.">
        <Switch
          value={insecureSkipVerify}
          onChange={(e) => setInsecureSkipVerify(e.currentTarget.checked)}
        />
      </Field>

      <Button type="submit" disabled={saving}>
        {saving ? 'Saving...' : 'Save settings'}
      </Button>
    </form>
  );
};
