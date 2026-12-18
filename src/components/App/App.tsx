import React, { useEffect, useState } from 'react';
import { AppRootProps } from '@grafana/data';
import { Alert, Button, Field, Switch, Tag, TextArea } from '@grafana/ui';
import {
  generateSortConfig,
  getBackendStatus,
  getSchedulerStates,
  inspectDashboard,
  restoreDashboardBackup,
  runSorterOnce,
  startScheduler,
  stopScheduler,
} from '../../services/dashboardService';
import {
  BackendStatus,
  CycleReport,
  DashboardSortConfig,
  InspectResponse,
  SchedulerState,
} from '../../types/dashboard';
import { DashboardSelector } from '../DashboardSelector/DashboardSelector';

export const App: React.FC<AppRootProps> = () => {
  const [status, setStatus] = useState<BackendStatus | null>(null);
  const [uid, setUid] = useState<string>('');
  const [snapshot, setSnapshot] = useState<InspectResponse | null>(null);
  const [configText, setConfigText] = useState<string>('');
  const [dryRun, setDryRun] = useState<boolean>(true);
  const [report, setReport] = useState<CycleReport | null>(null);
  const [schedulers, setSchedulers] = useState<SchedulerState[]>([]);

  const [loading, setLoading] = useState<boolean>(false);
  const [error, setError] = useState<string | null>(null);

  const refreshSchedulers = () => {
    getSchedulerStates()
      .then(setSchedulers)
      .catch(() => {});
  };

  useEffect(() => {
    getBackendStatus()
      .then(setStatus)
      .catch((err) => setError(err instanceof Error ? err.message : 'Backend unavailable'));
    refreshSchedulers();
  }, []);

  const handleInspect = async (targetUid: string) => {
    setLoading(true);
    setError(null);
    setReport(null);
    try {
      const data = await inspectDashboard(targetUid);
      setSnapshot(data);
      setUid(data.uid);
      if (data.schemaKind === 'v2') {
        const generated = await generateSortConfig(targetUid);
        setConfigText(JSON.stringify(generated, null, 2));
      } else {
        setConfigText(
          JSON.stringify(
            {
              uid: data.uid,
              enabled: true,
              apiMode: data.apiMode,
              intervalSeconds: 30,
              dryRun: true,
              panelChecks: [],
            },
            null,
            2
          )
        );
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to inspect dashboard');
    } finally {
      setLoading(false);
    }
  };

  const parseConfig = (): DashboardSortConfig | null => {
    try {
      const parsed = JSON.parse(configText) as DashboardSortConfig;
      parsed.dryRun = dryRun;
      return parsed;
    } catch {
      setError('Config JSON is invalid');
      return null;
    }
  };

  const handleRunOnce = async () => {
    const cfg = parseConfig();
    if (!cfg) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await runSorterOnce(cfg);
      setReport(res);
      await handleInspect(cfg.uid);
      setReport(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Sorter run failed');
    } finally {
      setLoading(false);
    }
  };

  const handleStart30s = async () => {
    const cfg = parseConfig();
    if (!cfg) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      await startScheduler(cfg);
      refreshSchedulers();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to start scheduler');
    } finally {
      setLoading(false);
    }
  };

  const handleStop30s = async (targetUid: string) => {
    setLoading(true);
    setError(null);
    try {
      await stopScheduler(targetUid);
      refreshSchedulers();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to stop scheduler');
    } finally {
      setLoading(false);
    }
  };

  const handleRestore = async () => {
    if (!snapshot) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      await restoreDashboardBackup(snapshot.uid);
      await handleInspect(snapshot.uid);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Restore failed');
    } finally {
      setLoading(false);
    }
  };

  const activeScheduler = schedulers.find((s) => s.uid === snapshot?.uid);

  return (
    <div style={{ padding: 24, maxWidth: 1100 }}>
      <h2>Dynamic Dashboard Sorter</h2>
      <p>
        Evaluates Prometheus health checks every 30 seconds and sorts Dashboard v2 server rows (or classic panels)
        by <strong>Critical → Warning → Healthy → No data</strong>, automatically restoring original layout on recovery.
      </p>

      {status && (
        <div style={{ display: 'flex', gap: 8, marginBottom: 12, flexWrap: 'wrap' }}>
          <Tag name={`API: ${status.apiMode}`} />
          <Tag name={`Prometheus: ${status.prometheusUrl}`} />
          {status.stateDir && <Tag name={`State: ${status.stateDir}`} />}
        </div>
      )}

      {status && !status.hasToken && (
        <Alert title="Service Account Token Needed" severity="warning">
          Configure a Grafana service account token in the plugin&apos;s Configuration tab before saving changes.
        </Alert>
      )}
      {error && (
        <Alert title="Error" severity="error">
          {error}
        </Alert>
      )}

      {schedulers.length > 0 && (
        <div style={{ marginBottom: 20 }}>
          <h4>Configured Schedulers</h4>
          <table style={{ width: '100%', borderCollapse: 'collapse' }}>
            <thead>
              <tr style={{ textAlign: 'left', borderBottom: '1px solid #444' }}>
                <th style={{ padding: 6 }}>UID</th>
                <th style={{ padding: 6 }}>Status</th>
                <th style={{ padding: 6 }}>Interval</th>
                <th style={{ padding: 6 }}>Last Run</th>
                <th style={{ padding: 6 }}>Last Result</th>
                <th style={{ padding: 6 }}>Actions</th>
              </tr>
            </thead>
            <tbody>
              {schedulers.map((s) => (
                <tr key={s.uid} style={{ borderBottom: '1px solid #2b2b2b' }}>
                  <td style={{ padding: 6 }}>{s.uid}</td>
                  <td style={{ padding: 6 }}>
                    <Tag name={s.running ? 'Running' : 'Stopped'} colorIndex={s.running ? 2 : 0} />
                  </td>
                  <td style={{ padding: 6 }}>{s.interval}</td>
                  <td style={{ padding: 6 }}>{s.lastRunAt ?? 'pending'}</td>
                  <td style={{ padding: 6 }}>{s.lastError || s.lastReport?.reason || (s.lastReport?.changed ? 'sorted' : 'ok')}</td>
                  <td style={{ padding: 6, display: 'flex', gap: 8 }}>
                    <Button size="sm" variant="secondary" onClick={() => handleInspect(s.uid)}>
                      Inspect
                    </Button>
                    {s.running && (
                      <Button size="sm" variant="destructive" onClick={() => handleStop30s(s.uid)}>
                        Stop
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <DashboardSelector selectedUid={uid} loading={loading} onSelectUid={setUid} onInspect={handleInspect} />

      {snapshot && (
        <div style={{ marginTop: 20 }}>
          <div style={{ display: 'flex', gap: 10, alignItems: 'center', marginBottom: 12, flexWrap: 'wrap' }}>
            <strong>{snapshot.title}</strong>
            <Tag name={`Schema: ${snapshot.schemaKind}`} />
            <Tag name={`API: ${snapshot.apiMode}`} />
            {snapshot.resourceVersion && <Tag name={`resourceVersion: ${snapshot.resourceVersion}`} />}
            {snapshot.hasBackup && <Tag name="Backup saved" colorIndex={2} />}
            {activeScheduler?.running && <Tag name="30s Scheduler Running" colorIndex={1} />}
          </div>

          {snapshot.schemaKind === 'v2' && snapshot.v2 && (
            <div style={{ marginBottom: 16 }}>
              <h4>Detected Tabs &amp; Server Rows</h4>
              {snapshot.v2.tabs.map((tab) => (
                <div key={tab.title || 'root'} style={{ marginBottom: 10 }}>
                  <strong>Tab: {tab.title || '(root)'}</strong>
                  <ol style={{ marginTop: 4 }}>
                    {tab.rows.map((r) => (
                      <li key={r.title + r.index}>
                        <strong>{r.title}</strong> (panels: {r.panelIds.join(', ')})
                      </li>
                    ))}
                  </ol>
                </div>
              ))}
            </div>
          )}

          <Field label="Sorter Rules JSON (edit pinned rows or thresholds as needed)">
            <TextArea
              rows={14}
              value={configText}
              onChange={(e) => setConfigText(e.currentTarget.value)}
              style={{ fontFamily: 'monospace' }}
            />
          </Field>

          <Field label="Dry Run (evaluate Prometheus and preview order without writing)">
            <Switch value={dryRun} onChange={(e) => setDryRun(e.currentTarget.checked)} />
          </Field>

          <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap', marginBottom: 16 }}>
            <Button variant="primary" disabled={loading || !configText} onClick={handleRunOnce}>
              {dryRun ? 'Run Dry-Run Sort' : 'Run Sort Once'}
            </Button>
            {!activeScheduler?.running ? (
              <Button variant="secondary" disabled={loading || !configText} onClick={handleStart30s}>
                Start 30s Scheduler
              </Button>
            ) : (
              <Button variant="destructive" disabled={loading} onClick={() => handleStop30s(snapshot.uid)}>
                Stop 30s Scheduler
              </Button>
            )}
            {snapshot.hasBackup && (
              <Button variant="secondary" disabled={loading} onClick={handleRestore}>
                Restore Original Layout
              </Button>
            )}
          </div>
        </div>
      )}

      {report && (
        <Alert
          title={report.skipped ? 'Sort Skipped / Dry-Run' : 'Dashboard Sorted'}
          severity={report.skipped ? 'info' : 'success'}
        >
          {report.reason && <div>{report.reason}</div>}
          {report.discoveredRows && report.discoveredRows.length > 0 && (
            <div>Auto-discovered rows: {report.discoveredRows.join(', ')}</div>
          )}
          {report.rowEvaluations && (
            <ul style={{ marginTop: 8 }}>
              {report.rowEvaluations.map((ev) => (
                <li key={`${ev.tabTitle}-${ev.rowTitle}`}>
                  [{ev.tabTitle}] <strong>{ev.rowTitle}</strong>: <code>{ev.status}</code>
                  {ev.pinned ? ' (pinned)' : ''}
                </li>
              ))}
            </ul>
          )}
        </Alert>
      )}
    </div>
  );
};
