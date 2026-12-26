/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed
 * with this work for additional information regarding copyright
 * ownership. The ASF licenses this file to You under the Apache
 * License, Version 2.0 (the "License"); you may not use this file
 * except in compliance with the License. You may obtain a copy of the
 * License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
 * implied. See the License for the specific language governing
 * permissions and limitations under the License.
 */

// ─── Response types ──────────────────────────────────────────────
// These mirror the JSON output from the Go backend handlers.

export interface SessionKey {
  sessId: string; // int64 as string
  tmId: string;
}

export interface SessionInfo {
  // Session identification
  sessionKey: SessionKey;
  host: string;
  clusterId: string;
  collectTime: string;

  // pg_stat_activity fields
  pid: number;
  user: string;
  database: string;
  applicationName: string;
  clientAddr: string;
  clientHostname: string;
  clientPort: number;
  backendStart: string;
  xactStart: string;
  queryStart: string;
  stateChange: string;
  waitingReason: string;
  waiting: boolean;
  state: string;
  backendXid: string;
  backendXmin: string;
  rsgId: number;
  rsgName: string;
  rsgQueueDuration: string;
  /** Tags and assignment rule of the session's last transaction, when the cluster has query_assignment. */
  queryTags?: string;
  assignmentRule?: string;
  /** Seconds waiting for a resource group or queue; null when not queued. */
  queuedSeconds: number | null;
  blockedBySessId: number;
  waitMode: string;
  lockedItem: string;
  lockedMode: string;
  waitEventType: string;
  waitEvent: string;

  // Computed fields
  totalRunningTimeSeconds: number;

  // Running query info
  runningQuery: QueryKey | null;
  runningQueryStatus: string;
  runningQueryText: string;
  runningQueryLevel: number;
  runningQuerySlices: number;
  runningQueryError: string;
  blockedSessionLevel: number;

  // Running query detailed info
  runningQueryInfo: QueryDetailInfo | null;

  // Metrics
  totalMetrics: GPMetrics | null;
  lastMetrics: GPMetrics | null;
  queryMetrics: GPMetrics | null;

  // Aggregated metrics
  aggregatedMetrics: AggregatedMetrics | null;

  // Nested queries
  queries: QueryDesc[];
}

export interface QueryDesc {
  queryKey: QueryKey;
  queryText: string;
  queryStart: string;
  queryDurationSeconds: number;
  status: string;
}

export interface QueryKey {
  ssid: number;
  ccnt: number;
}

export interface QueryDetailInfo {
  generator: string;
  queryId: number;
  planId: number;
  queryText: string;
  planText: string;
  userName: string;
  databaseName: string;
  rsgname: string;
  analyzeText: string;
  submitTime: string;
  startTime: string;
  endTime: string;
}

export interface QueryInfo {
  queryKey: QueryKey;
  queryText: string;
  queryStart: string;
  queryDurationSeconds: number;
  status: string;
  sessionKey: SessionKey;
  user: string;
  database: string;
  rsgName: string;
  /** Tags and assignment rule of the session's last transaction, when the cluster has query_assignment. */
  queryTags?: string;
  assignmentRule?: string;
  host: string;
  pid: number;
  state: string;
  waitEventType: string;
  waitEvent: string;
  /** Seconds waiting for a resource group or queue; null when not queued. */
  queuedSeconds?: number | null;
  /** Work files of the running query; only in the running-queries list. */
  spillBytes?: number;
  runningQueryLevel: number;
  runningQuerySlices: number;
  runningQueryError: string;
  metrics: GPMetrics | null;

  // QueryStat fields
  clusterId: string;
  collectTime: string;
  statKind: string;
  startTime: string;
  endTime: string;
  completed: boolean;
  message: string;
  blockedBySessId: number;
  waitMode: string;
  lockedItem: string;
  lockedMode: string;
  sessionState: string;
  slices: number;

  // Detailed query info
  queryInfo: QueryDetailInfo | null;
  aggregatedMetrics: AggregatedMetrics | null;

  // Segment metrics
  segmentMetrics: SegmentMetricsInfo[];
}

export interface NetworkStat {
  totalBytes: number;
  tupleBytes: number;
  chunks: number;
}

export interface InterconnectStat {
  totalRecvQueueSize: number;
  recvQueueSizeCountingTime: number;
  totalCapacity: number;
  capacityCountingTime: number;
  totalBuffers: number;
  bufferCountingTime: number;
  activeConnectionsNum: number;
  retransmits: number;
  startupCachedPktNum: number;
  mismatchNum: number;
  crcErrors: number;
  sndPktNum: number;
  recvPktNum: number;
  disorderedPktNum: number;
  duplicatedPktNum: number;
  recvAckNum: number;
  statusQueryMsgNum: number;
}

export interface SystemStat {
  runningTimeSeconds: number;
  userTimeSeconds: number;
  kernelTimeSeconds: number;
  vsize: number;
  rss: number;
  vmPeakKb: number;
  rchar: number;
  wchar: number;
  syscr: number;
  syscw: number;
  readBytes: number;
  writeBytes: number;
  cancelledWriteBytes: number;
}

export interface Instrumentation {
  ntuples: number;
  nloops: number;
  tuplecount: number;
  firsttuple: number;
  startup: number;
  total: number;
  sharedBlksHit: number;
  sharedBlksRead: number;
  sharedBlksDirtied: number;
  sharedBlksWritten: number;
  localBlksHit: number;
  localBlksRead: number;
  localBlksDirtied: number;
  localBlksWritten: number;
  tempBlksRead: number;
  tempBlksWritten: number;
  blkReadTime: number;
  blkWriteTime: number;
  startupTime: number;
  inheritedCalls: number;
  inheritedTime: number;
  sent: NetworkStat | null;
  received: NetworkStat | null;
  interconnect: InterconnectStat | null;
}

export interface SpillInfo {
  fileCount: number;
  totalBytes: number;
}

export interface GPMetrics {
  // Summary fields
  cpuUsage: number;
  memoryUsage: number;
  diskRead: number;
  diskWrite: number;
  networkSent: number;
  networkReceived: number;

  // Detailed fields
  systemStat: SystemStat | null;
  instrumentation: Instrumentation | null;
  spill: SpillInfo | null;
}

export interface AggregatedMetrics {
  calls: number;
  minTime: number;
  maxTime: number;
  meanTime: number;
  stddevTime: number;
  totalTime: number;
}

export interface ProcIO {
  rchar: number;
  wchar: number;
  syscr: number;
  syscw: number;
  readBytes: number;
  writeBytes: number;
  cancelledWriteBytes: number;
}

export interface ProcSpill {
  size: number;
  files: number;
}

export interface RuntimeMetrics {
  utime: number;
  stime: number;
  vmPeak: number;
  vmRss: number;
  state: string;
  procIo: ProcIO | null;
  procSpill: ProcSpill | null;
}

export interface ProcStat {
  utime: number;
  stime: number;
  vsize: number;
  rss: number;
}

export interface ProcStatus {
  vmPeak: number;
  vmRss: number;
}

export interface GpPidProcInfo {
  gpSegmentId: string;
  sessId: string;
  pid: string;
  cmdline: string;
  state: string;
  procStat: ProcStat | null;
  procStatus: ProcStatus | null;
  procIo: ProcIO | null;
  procSpill: ProcSpill | null;
  ccnt: number;
  sliceId: string;
}

export interface PidProcInfoResponse {
  pidProcData: GpPidProcInfo[];
  nextPageToken: string;
}

export interface SkewInfo {
  skew: number;
  segindex: number;
}

export interface DataQuality {
  segmentsExpected: number;
  segmentsReceived: number;
  isPartial: boolean;
  freshnessMs: number;
}

export interface RuntimeMetricsCell {
  sliceId: number;
  segindex: number;
  runtimeMetrics: RuntimeMetrics | null;
}

export interface QueryRunningMetricsResponse {
  sliceId: number[];
  segindex: number[];
  runtimeMetrics: RuntimeMetricsCell[];
  skew: SkewInfo | null;
  dataQuality: DataQuality | null;
}

export interface QueryReplayTotal {
  cpuTicks: number;
  rssBytes: number;
  spillBytes: number;
  readBytes: number;
  writeBytes: number;
  cellCount: number;
}

export interface QueryReplayFrame {
  index?: number;
  time: string;
  /** Empty unless hasCells is true. */
  cells: RuntimeMetricsCell[];
  /** True when this response includes the frame's cells. */
  hasCells?: boolean;
  /** False for older frames that only keep totals (outside the detail window). */
  detailed?: boolean;
  dataQuality: DataQuality | null;
  total: QueryReplayTotal;
}

export interface QueryRuntimeReplayResponse {
  available: boolean;
  message?: string;
  queryKey: { ssid: number; ccnt: number };
  frames: QueryReplayFrame[];
  totalFrames?: number;
  cellsMode?: string;
  sliceIds: number[];
  segindexes: number[];
  firstSample?: string;
  lastSample?: string;
}

export interface SegmentKey {
  dbid: number;
  segindex: number;
}

export interface SegmentMetricsInfo {
  segmentKey: SegmentKey | null;
  clusterId: string;
  hostname: string;
  collectTime: string;
  queryStatus: string;
  startTime: string;
  endTime: string;
  metrics: GPMetrics | null;
}

export interface SessionStat {
  state: string;
  count: number;
}

export interface SessionsResponse {
  sessions: SessionInfo[];
  nextPageToken: string;
  totalCount: string;
  hiddenOwn: number;
}

export interface SessionResponse {
  session: SessionInfo;
}

export interface QueriesResponse {
  queries: QueryInfo[];
  nextPageToken: string;
  totalCount: string;
  hiddenOwn: number;
}

export interface QueryResponse {
  query: QueryInfo;
}

export interface SessionStatsResponse {
  stats: SessionStat[];
  hiddenOwn: number;
}

export interface LockQueryKey {
  ssid: number;
  ccnt: number;
}

export interface LockTreeNode {
  sessionId: number;
  tmId: number;
  pid: number;
  user: string;
  database: string;
  host: string;
  applicationName: string;
  state: string;
  blocked: boolean;
  blockedBySessId: number;
  blockedLevel: number;
  waitSeconds: number;
  waitMode: string;
  lockedItem: string;
  lockedMode: string;
  queryText: string;
  queryKey?: LockQueryKey;
  children: LockTreeNode[];
}

export interface LockDetail {
  database: string;
  segmentId: number;
  sessionId: number;
  pid: number;
  lockType: string;
  relation: string;
  schema: string;
  relationOid: string;
  mode: string;
  granted: boolean;
  transactionId: string;
  virtualXid: string;
  virtualTransaction: string;
}

export interface LocksResponse {
  summary: {
    blockedSessions: number;
    blockingChains: number;
    waitingLocks: number;
    totalLocks: number;
  };
  tree: LockTreeNode[];
  locks: LockDetail[];
  /** True when the server sent only part of the lock rows. */
  locksTruncated?: boolean;
}

export interface HistoryQuery {
  clusterId: string;
  hostname: string;
  ssid: number;
  tmId: number;
  ccnt: number;
  queryId: string;
  planId: string;
  user: string;
  database: string;
  rsgName: string;
  statKind: string;
  aggKey: string;
  queryStatus: string;
  startTime: string;
  endTime: string;
  collectTime: string;
  completed: boolean;
  queryText: string;
  querySlices: number;
  calls: number;
  durationSeconds: number;
  totalRunningSeconds: number;
  totalRss: number;
  totalSpillTotalBytes: number;
  totalNtuples: number;
  totalNloops: number;
  errorMessage: string;
}

export interface QueryHistoryDetail extends HistoryQuery {
  /** Another cluster, which shares the archive, ran the query. */
  otherCluster: boolean;
  planText: string;
  planJson: string;
  analyzeJson: string;
  templateQueryText: string;
  totalUserSeconds: number;
  totalKernelSeconds: number;
  totalVsize: number;
  totalVmPeakKb: number;
  totalReadBytes: number;
  totalWriteBytes: number;
  totalTupleCount: number;
  totalFirstTuple: number;
  totalStartup: number;
  totalSpillFileCount: number;
  totalSharedBlksHit: number;
  totalSharedBlksRead: number;
  totalTempBlksRead: number;
  totalTempBlksWritten: number;
  totalBlkReadTime: number;
  totalBlkWriteTime: number;
  minTime: number;
  maxTime: number;
  meanTime: number;
  stddevTime: number;
  totalTime: number;
  totalSentTotalBytes: number;
  totalReceiveTotalBytes: number;
  totalStartupTime: number;
  totalTotalCost: number;
}

export interface QueryHistoryResponse {
  available: boolean;
  message?: string;
  queries: HistoryQuery[];
  total: number;
  page: number;
  pageSize: number;
}

export interface QueryHistoryDetailResponse {
  query: QueryHistoryDetail;
}

export interface StorageDatabase {
  name: string;
  sizeBytes: number;
}

export interface StorageSchema {
  database: string;
  schema: string;
  tableBytes: number;
  indexBytes: number;
}

export interface StorageTable {
  database: string;
  schema: string;
  table: string;
  oid: number;
  /** Number of leaf partitions, 0 for a plain table. */
  partitions: number;
  tableBytes: number;
  indexBytes: number;
}

export interface StorageSkewSegment {
  segmentId: number;
  rowCount: number;
  sizeBytes: number;
}

export interface StorageSkew {
  database: string;
  schema: string;
  table: string;
  oid: number;
  coefficient: number;
  segments: StorageSkewSegment[];
}

export interface DiskForecast {
  hostname: string;
  mountPoint: string;
  status: "filling" | "slow" | "not_growing" | "too_short";
  /** Length of the history that was used. */
  days: number;
  bytesPerDay: number;
  earliest?: string;
  latest?: string;
}

export interface DatabaseError {
  database: string;
  error: string;
}

export interface StorageWorkfileSegment {
  segmentId: number;
  hostname: string;
  sizeBytes: number;
  numFiles: number;
}

export interface StorageWorkfileQuery {
  database: string;
  pid: number;
  ssid: number;
  ccnt: number;
  user: string;
  queryText: string;
  segmentId: number;
  sizeBytes: number;
  numFiles: number;
}

export interface HostFilesystem {
  mountPoint: string;
  device: string;
  fsType: string;
  totalBytes: number;
  usedBytes: number;
  freeBytes: number;
  availableBytes: number;
  usedPercent: number;
}

export interface HostFilesystemInfo {
  hostname: string;
  filesystems: HostFilesystem[];
}

export interface StorageOverviewResponse {
  databases: StorageDatabase[];
  schemas: StorageSchema[];
  tables: StorageTable[];
  skew: StorageSkew[];
  workfileSegments: StorageWorkfileSegment[];
  workfileQueries: StorageWorkfileQuery[];
  collectedAt: string;
  /** Schemas, tables and skew come from the last maintenance scan. */
  scannedAt: string | null;
  skewCheckedAt: string | null;
  skewMaxTables: number;
  databaseErrors: DatabaseError[];
  hostDisks: HostFilesystemInfo[];
  hostDisksError?: string;
  forecasts: DiskForecast[];
  forecastsError?: string;
}

export interface TableObjectNode {
  name: string;
  oid: number;
  relKind: string;
  isPartition: boolean;
  /** Number of leaf partitions folded under this partitioned table. */
  partitionCount?: number;
}

export interface SchemaObjectNode {
  name: string;
  tables: TableObjectNode[];
}

export interface DatabaseObjectNode {
  name: string;
  schemas: SchemaObjectNode[];
  /** Set when this database could not be read; schemas is then empty. */
  error?: string;
}

export interface DatabaseTreeResponse {
  databases: DatabaseObjectNode[];
  collectedAt: string;
  fromCache?: boolean;
  stale?: boolean;
}

export interface TableColumn {
  position: number;
  name: string;
  dataType: string;
  notNull: boolean;
  defaultExpr: string;
}

export interface TableSegment {
  segmentId: number;
  hostname: string;
  rowCount: number;
  sizeBytes: number;
}

export interface TableIndex {
  oid: number;
  name: string;
  isUnique: boolean;
  isPrimary: boolean;
  isValid: boolean;
  definition: string;
  sizeBytes: number;
  scanCount: number;
  tuplesRead: number;
  tuplesFetched: number;
}

export interface TablePartition {
  oid: number;
  name: string;
  level: number;
  isLeaf: boolean;
  bound: string;
}

export interface TableDetail {
  database: string;
  schema: string;
  name: string;
  oid: number;
  owner: string;
  relKind: string;
  isPartition: boolean;
  relTuples: number;
  relPages: number;
  distribution: string;
  partitionKey: string;
  partitionBound: string;
  accessMethod: string;
  storageType: string;
  compression: string;
  columns: TableColumn[];
  ddl: string;
  tableBytes: number;
  indexBytes: number;
  dataBytes: number;
  toastBytes: number;
  additionalBytes: number;
  totalBytes: number;
  rowEstimate: number;
  deadTuples: number;
  lastVacuum: string | null;
  lastAutovacuum: string | null;
  lastAnalyze: string | null;
  lastAutoanalyze: string | null;
  bloatActualPages: number;
  bloatExpectedPages: number;
  bloatRatioPercent: number;
  bloatBytes: number;
  bloatDiagnosis: string;
  segments: TableSegment[];
  indexes: TableIndex[];
  partitions: TablePartition[];
}

export interface TableDetailResponse {
  table: TableDetail;
}

export interface RecommendationMeasurement {
  label: string;
  value: string;
}

export interface RecommendationItem {
  id: string;
  kind: string;
  severity: string;
  score: number;
  database: string;
  schema: string;
  table: string;
  oid: number;
  reason: string;
  measurements: RecommendationMeasurement[];
  suggestion: string;
  lock: string;
  cost: string;
  hint?: string;
  /** Set when the finding is about partitions of the table. */
  partitionCount?: number;
  partitions?: RecommendationPart[];
}

/** One partition; the list has only the worst ones. */
export interface RecommendationPart {
  schema: string;
  table: string;
  reason: string;
  measurements: RecommendationMeasurement[];
  suggestion: string;
}

export interface RecommendationThresholds {
  vacuumMinDeadTuples: number;
  vacuumDeadTuplePercent: number;
  vacuumBloatPercent: number;
  vacuumAoInvisiblePercent: number;
  analyzeMinModifiedRows: number;
  analyzeModifiedPercent: number;
  analyzeNeverMinTableBytes: number;
  skewMinCoefficient: number;
  skewMinRows: number;
  skewMaxTables: number;
  aoHiddenMaxTables: number;
  indexBloatPercent: number;
  indexMinBytes: number;
  freezeMinAge: number;
}

/** The thresholds an admin may change at run time. */
export type RecommendationLimits = Pick<
  RecommendationThresholds,
  | "vacuumMinDeadTuples"
  | "vacuumDeadTuplePercent"
  | "vacuumBloatPercent"
  | "vacuumAoInvisiblePercent"
  | "analyzeMinModifiedRows"
  | "analyzeModifiedPercent"
  | "indexBloatPercent"
  | "freezeMinAge"
  | "skewMinCoefficient"
>;

export interface RecommendationLimitsState {
  version: number;
  /** True when the limits were changed in the UI. */
  changed: boolean;
  /** False when the server has no file to save them in. */
  editable: boolean;
  updatedAt?: string;
  updatedBy?: string;
}

export interface ScanSchedule {
  enabled: boolean;
  /** HH:MM in the time zone of the coordinator host. */
  start: string;
  end: string;
}

export interface ScanRun {
  trigger: "schedule" | "manual" | "startup";
  user?: string;
  startedAt: string;
  finishedAt?: string;
  outcome?: "completed" | "partial" | "failed" | "out_of_time" | "interrupted";
  error?: string;
  database?: string;
  done: number;
  total: number;
}

export interface ScanStatus {
  schedule: ScanSchedule;
  fromConfig: boolean;
  version: number;
  editable: boolean;
  timeZone: string;
  nextRun: string | null;
  running: ScanRun | null;
  lastRun: ScanRun | null;
}

export interface ScannedDatabase {
  database: string;
  scannedAt: string;
  durationMs: number;
  tables: number;
  warnings: string[];
}

export interface RecommendationsResponse {
  thresholds: RecommendationThresholds;
  limits: RecommendationLimitsState;
  counts: Record<string, number>;
  recommendations: RecommendationItem[];
  databases: ScannedDatabase[];
  /** Databases that failed in the last scan; what is shown for them is older. */
  databaseErrors: DatabaseError[];
  scan: ScanStatus;
}

export type TableUseKind = "cold" | "unclear" | "read";
export type ActivitySource = "gp_relaccess_stats" | "counters";
export type RelaccessState =
  | "active"
  | "disabled"
  | "not_installed"
  | "not_loaded"
  | "not_available"
  | "failed";

export interface TableUse {
  database: string;
  schema: string;
  table: string;
  oid: number;
  relKind: string;
  partitions: number;
  sizeBytes: number;
  tableBytes: number;
  indexBytes: number;
  observedSince: string;
  lastRead: string | null;
  lastWrite: string | null;
  lastReader?: string;
  lastWriter?: string;
  /** Statements; null when only the counters of the segments are known. */
  reads: number | null;
  writes: number | null;
  filesChangedAt: string | null;
  source: ActivitySource;
  use: TableUseKind;
  /** Days without a known read, up to the scan. */
  unreadDays: number;
  scannedAt: string;
}

export interface TableSum {
  tables: number;
  bytes: number;
}

export interface DatabaseActivity {
  database: string;
  scannedAt: string;
  tables: number;
  source: ActivitySource;
  relaccess: RelaccessState;
  fileTimes: boolean;
  observedSince: string;
  restarted?: string;
  error?: string;
}

export interface TableActivityResponse {
  days: number;
  databases: DatabaseActivity[];
  cold: TableSum;
  unclear: TableSum;
  read: TableSum;
  /** Small tables that the scan does not list one by one. */
  other: TableSum;
  items: TableUse[];
  total: number;
  page: number;
  pageSize: number;
}

export interface SizeHistoryState {
  available: boolean;
  reason?: string;
}

export interface SizeGrowth {
  database: string;
  schema?: string;
  table?: string;
  firstAt: string;
  lastAt: string;
  firstBytes: number;
  lastBytes: number;
  /** Null until the sizes span at least one day. */
  bytesPerDay: number | null;
}

export interface SizePoint {
  database?: string;
  time: string;
  tableBytes: number;
  indexBytes: number;
}

export interface TableGrowthResponse {
  databases: SizeGrowth[];
  points: SizePoint[];
  items: SizeGrowth[];
  total: number;
  page: number;
  pageSize: number;
  days: number;
  history: SizeHistoryState;
}

export interface TableHistoryResponse {
  /** Null when the last scan does not list the table. */
  use: TableUse | null;
  points: SizePoint[];
  days: number;
  history: SizeHistoryState;
}

export interface ConfigAdvisorDetail {
  label: string;
  value: string;
}

export interface ConfigAdvisorCheck {
  id: string;
  setting: string;
  title: string;
  severity: string;
  current: string;
  recommended: string;
  reason: string;
  fix: string;
  docUrl: string;
  details: ConfigAdvisorDetail[] | null;
}

export interface ConfigAdvisorSummary {
  total: number;
  ok: number;
  info: number;
  warning: number;
  critical: number;
  unknown: number;
}

export interface ConfigMatrixColumn {
  name: string;
  label: string;
  unit: string;
}

export interface ConfigMatrixRow {
  host: string;
  role: string;
  segmentIds: number[];
  values: Record<string, string>;
}

export interface ConfigAdvisorMemoryBasis {
  hostname: string;
  memoryTotalBytes: number;
  swapTotalBytes: number;
  primarySegments: number;
  mirrorSegments: number;
  maxActingPrimaries: number;
  gpVmemGB: number;
  recommendedLimitMB: number;
}

export interface ConfigAdvisorReport {
  generatedAt: string;
  summary: ConfigAdvisorSummary;
  checks: ConfigAdvisorCheck[];
  matrixColumns: ConfigMatrixColumn[];
  matrixRows: ConfigMatrixRow[];
  memoryBasis: ConfigAdvisorMemoryBasis[];
  missingMemoryHosts?: string[];
}

export interface HostConfigAdvisorReport {
  generatedAt: string;
  summary: ConfigAdvisorSummary;
  checks: ConfigAdvisorCheck[];
  matrixColumns: ConfigMatrixColumn[];
  matrixRows: ConfigMatrixRow[];
  memoryBasis: ConfigAdvisorMemoryBasis[];
  hostCount: number;
}

export interface HostPXFStatus {
  hostname: string;
  reachable: boolean;
  status: string;
  version: string;
  apiVersion: string;
  buildTime: string;
  error?: string;
  jvmMemoryUsedBytes: number;
  processCpuUsage: number;
  processUptimeSeconds: number;
  metricCount: number;
  pxfMetricNames: string[] | null;
}

export interface PXFActivity {
  segmentId: number;
  sessionId: number;
  commandCount: number;
  xid: string;
  operation: string;
  user: string;
  server: string;
  profile: string;
  schemaName: string;
  tableName: string;
  dataSource: string;
  queryStart: string | null;
  pxfHost: string;
}

export interface PXFActivityReport {
  available: boolean;
  database?: string;
  extensionVersion?: string;
  activities: PXFActivity[];
  message?: string;
}

export interface PXFOverviewResponse {
  generatedAt: string;
  hosts: HostPXFStatus[];
  hostsError?: string;
  activity: PXFActivityReport;
}

export interface BackupRecord {
  timestamp: string;
  backupTime: string | null;
  endTime: string | null;
  status: string;
  database: string;
  backupType: string;
  backupVersion: string;
  databaseVersion: string;
  compressionType: string;
  compressed: boolean;
  plugin: string;
  pluginVersion: string;
  segmentCount: number;
  withStatistics: boolean;
  backupDir: string;
  dateDeleted: string;
  deleted: boolean;
  durationSeconds: number;
  leafPartitionData: boolean;
  singleDataFile: boolean;
  /** Names as gpbackup wrote them. */
  includeSchemas?: string[];
  includeTables?: string[];
  excludeSchemas?: string[];
  excludeTables?: string[];
  /** The earlier backups that an incremental one is built on, oldest first. */
  needs?: string[];
}

export interface BackupSummary {
  total: number;
  successful: number;
  failed: number;
  inProgress: number;
  deleted: number;
  lastSuccessAt: string | null;
}

export interface BackupHistoryReport {
  available: boolean;
  message?: string;
  historyFile?: string;
  generatedAt: string;
  summary: BackupSummary;
  backups: BackupRecord[];
  /** Null when it is not known what is installed. */
  tools: { directory: string; missing: string[]; hint?: string } | null;
}

export interface PgExtensionInfo {
  name: string;
  defaultVersion: string;
  installedVersion: string;
  comment: string;
}

export interface PgAvailableExtensionInfo {
  name: string;
  defaultVersion: string;
  comment: string;
}

export interface DatabaseExtensionsInfo {
  databaseName: string;
  extensions: PgExtensionInfo[];
  error?: string;
}

export interface ExtensionsResponse {
  databases: DatabaseExtensionsInfo[];
  available: PgAvailableExtensionInfo[];
  /** When the server read the lists from the databases. */
  readAt: string;
  availableError?: string;
}

export interface DatabasesResponse {
  databases: string[];
}

export interface TerminateResponse {
  statusCode: string;
  statusText: string;
}

export interface CancelQueryResult {
  ssid: number;
  ccnt: number;
  status: "cancelled" | "changed" | "not_found" | "failed";
  message?: string;
}

export interface CancelQueriesResponse {
  results: CancelQueryResult[];
}

export interface TerminateResponses {
  terminateResponse: TerminateResponse[];
}

export interface PlanNodeProgress {
  id: number;
  parentId: number;
  sliceId: number;
  name: string;
  relation: string;
  status: "unknown" | "noOutput" | "running" | "finished" | "ended";
  rows: number;
  estimatedRows: number;
  loops: number;
  rowsPerSecond: number;
  processes: number;
  expectedProcesses: number;
  maxRows: number;
  maxSegment: number;
  spilled: boolean;
  lastSeen?: string;
}

export interface NodeProgressResponse {
  status: "disabled" | "unsupported" | "noData" | "running" | "ended";
  sampledAt?: string;
  failedHosts: number;
  nodes: PlanNodeProgress[];
}
