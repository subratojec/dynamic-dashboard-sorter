export type APIMode = 'auto' | 'resource-v2' | 'resource-v2beta1' | 'resource-v1' | 'resource-v1beta1' | 'legacy';

export type HealthStatus = 'critical' | 'warning' | 'healthy' | 'no-data';

export interface GridPos {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface PanelInfo {
  id: number;
  title: string;
  type: string;
  gridPos: GridPos;
  eligible: boolean;
  ineligibleReason?: string;
}

export interface V2RowInfo {
  index: number;
  title: string;
  collapse: boolean;
  elementNames: string[];
  panelIds: number[];
}

export interface V2TabInfo {
  title: string;
  rows: V2RowInfo[];
}

export interface V2Structure {
  layoutKind: string;
  tabs: V2TabInfo[];
}

export interface InspectResponse {
  uid: string;
  title: string;
  folderUid?: string;
  namespace?: string;
  apiMode: APIMode;
  schemaKind: 'v2' | 'classic';
  version: number;
  resourceVersion?: string;
  hasBackup: boolean;
  panels: PanelInfo[];
  v2?: V2Structure;
}

export interface MoveRequest {
  uid: string;
  panelId: number;
  x?: number;
  y?: number;
  swapWithPanelId?: number;
  dryRun: boolean;
  message?: string;
}

export interface MoveResult {
  uid: string;
  title: string;
  apiMode: APIMode;
  dryRun: boolean;
  changed: boolean;
  skipped: boolean;
  reason?: string;
  previousVersion: number;
  newVersion: number;
  previousResourceVersion?: string;
  newResourceVersion?: string;
  beforePanels: PanelInfo[];
  afterPanels: PanelInfo[];
}

export interface CheckRule {
  name: string;
  panelId?: number;
  expr: string;
  kind: 'up_one' | 'http_status' | 'threshold_high' | 'threshold_low' | 'isp_link';
  warningThreshold?: number;
  criticalThreshold?: number;
}

export interface RowRuleConfig {
  rowTitle: string;
  pinned?: boolean;
  checks: CheckRule[];
}

export interface TabRuleConfig {
  tabTitle: string;
  enabled: boolean;
  rows: RowRuleConfig[];
}

export interface DashboardSortConfig {
  uid: string;
  enabled: boolean;
  apiMode: APIMode;
  namespace?: string;
  intervalSeconds?: number;
  dryRun?: boolean;
  autoDiscoverRows?: boolean;
  tabs?: TabRuleConfig[];
  panelChecks?: CheckRule[];
}

export interface RowEvaluation {
  tabTitle: string;
  rowTitle: string;
  pinned: boolean;
  status: HealthStatus;
}

export interface V2TabSortResult {
  tabTitle: string;
  changed: boolean;
  skipped: boolean;
  reason?: string;
  previousResourceVersion?: string;
  newResourceVersion?: string;
  beforeRows: string[];
  afterRows: string[];
}

export interface CycleReport {
  uid: string;
  title: string;
  schemaKind: 'v2' | 'classic';
  timestamp: string;
  dryRun: boolean;
  changed: boolean;
  skipped: boolean;
  reason?: string;
  error?: string;
  discoveredRows?: string[];
  rowEvaluations?: RowEvaluation[];
  v2TabResults?: V2TabSortResult[];
}

export interface SchedulerState {
  uid: string;
  running: boolean;
  interval: string;
  dryRun: boolean;
  lastRunAt?: string;
  lastReport?: CycleReport;
  lastError?: string;
}

export interface BackendStatus {
  ready: boolean;
  hasToken: boolean;
  grafanaUrl: string;
  prometheusUrl: string;
  namespace: string;
  apiMode: APIMode;
}

export interface AppPluginSettings {
  grafanaUrl?: string;
  prometheusUrl?: string;
  namespace?: string;
  apiMode?: APIMode;
  savedConfigs?: DashboardSortConfig[];
  savedBackups?: Record<string, unknown>;
}
