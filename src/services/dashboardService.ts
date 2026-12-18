import { getBackendSrv } from '@grafana/runtime';
import {
  BackendStatus,
  CycleReport,
  DashboardSortConfig,
  InspectResponse,
  MoveRequest,
  MoveResult,
  SchedulerState,
} from '../types/dashboard';

export const PLUGIN_ID = 'subrato-dashboardsorter-app';
const RESOURCE_BASE = `/api/plugins/${PLUGIN_ID}/resources`;

export async function getBackendStatus(): Promise<BackendStatus> {
  return getBackendSrv().get<BackendStatus>(`${RESOURCE_BASE}/status`);
}

export async function inspectDashboard(uid: string): Promise<InspectResponse> {
  return getBackendSrv().get<InspectResponse>(`${RESOURCE_BASE}/dashboards/inspect`, { uid });
}

export async function moveDashboardPanel(req: MoveRequest): Promise<MoveResult> {
  return getBackendSrv().post<MoveResult>(`${RESOURCE_BASE}/dashboards/move`, req);
}

export async function restoreDashboardBackup(uid: string): Promise<MoveResult> {
  return getBackendSrv().post<MoveResult>(`${RESOURCE_BASE}/dashboards/restore`, { uid });
}

export async function generateSortConfig(uid: string): Promise<DashboardSortConfig> {
  return getBackendSrv().post<DashboardSortConfig>(`${RESOURCE_BASE}/sorter/generate-config`, { uid });
}

export async function runSorterOnce(cfg: DashboardSortConfig): Promise<CycleReport> {
  return getBackendSrv().post<CycleReport>(`${RESOURCE_BASE}/sorter/run-once`, cfg);
}

export async function startScheduler(cfg: DashboardSortConfig): Promise<SchedulerState> {
  return getBackendSrv().post<SchedulerState>(`${RESOURCE_BASE}/sorter/start`, cfg);
}

export async function stopScheduler(uid: string): Promise<SchedulerState> {
  return getBackendSrv().post<SchedulerState>(`${RESOURCE_BASE}/sorter/stop`, { uid });
}

export async function getSchedulerStates(): Promise<SchedulerState[]> {
  return getBackendSrv().get<SchedulerState[]>(`${RESOURCE_BASE}/sorter/status`);
}

export interface DashboardSearchHit {
  uid: string;
  title: string;
  folderTitle?: string;
  url?: string;
}

export async function searchClassicDashboards(query = ''): Promise<DashboardSearchHit[]> {
  return getBackendSrv().get<DashboardSearchHit[]>('/api/search', {
    type: 'dash-db',
    query,
    limit: 50,
  });
}
