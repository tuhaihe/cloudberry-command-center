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

import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import dayjs, { type Dayjs } from "dayjs";
import {
  Alert,
  Button,
  Card,
  DatePicker,
  Descriptions,
  Drawer,
  Empty,
  Input,
  InputNumber,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import { FilterOutlined, ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import {
  getQueryHistory,
  getQueryHistoryDetail,
  historyExportUrl,
  type HistoryQuery,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import ExportButton from "../components/ExportButton";
import PlanText from "../components/PlanText";
import PlanReplayPanel from "../components/PlanReplayPanel";
import { QueryLogErrorsCard } from "../components/LogErrors";
import QueryDiagnosisPanel from "../components/QueryDiagnosisPanel";
import { diagnosisSourceFromHistory } from "../diagnosis";
import QueryStatusBadge from "../components/QueryStatusBadge";
import { useTheme } from "../contexts/ThemeContext";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { getCodeBlockStyle } from "../theme";
import { parseHistoryFilters, withHistoryFilters, type HistoryFilters } from "../historyFilters";
import { formatBytes, formatDurationNs, megabytesToBytes } from "../format";
import { readUsageFilter, writeUsageFilter, USAGE_FILTERS, type UsageFilter } from "../api/usage";
import { groupLabels, usageName } from "../usage";

const { Text } = Typography;
const { RangePicker } = DatePicker;

const queryStatusOptions = [
  { label: "Done", value: "QUERY_STATUS_DONE" },
  { label: "Error", value: "QUERY_STATUS_ERROR" },
  { label: "Canceled", value: "QUERY_STATUS_CANCELED" },
  { label: "Start", value: "QUERY_STATUS_START" },
  { label: "End", value: "QUERY_STATUS_END" },
];

const statKindOptions = [
  { label: "Precise", value: "SK_PRECISE" },
  { label: "Aggregated", value: "SK_AGGREGATED" },
];

const minimumFields = [
  { key: "minCpuSec", placeholder: "Min CPU time (s)" },
  { key: "minPeakMemoryKb", placeholder: "Min peak memory (MB)" },
  { key: "minSpillBytes", placeholder: "Min spill (MB)" },
  { key: "minDiskReadBytes", placeholder: "Min disk read (MB)" },
  { key: "minDiskWriteBytes", placeholder: "Min disk write (MB)" },
  { key: "minPlanCost", placeholder: "Min plan cost" },
] as const;

type MinimumKey = (typeof minimumFields)[number]["key"];

/** Longest regular expression that the server accepts. */
const MAX_PATTERN_LENGTH = 500;

/** The form. Sizes are in MB, and the query text has a choice of how to match. */
interface Draft extends Pick<HistoryFilters, "status" | "statKind"> {
  user: string;
  database: string;
  text: string;
  regex: boolean;
  application: string;
  errorText: string;
  resourceGroup: string;
  minDuration: number | null;
  maxDuration: number | null;
  minimums: Partial<Record<MinimumKey, number | null>>;
  showSystem: boolean;
}

const MEGABYTE = 1024 * 1024;

function draftFromFilters(filters: HistoryFilters): Draft {
  const size = (value: number | undefined, unit: number) =>
    value === undefined ? null : Number((value / unit).toFixed(3));
  return {
    user: filters.user ?? "",
    database: filters.database ?? "",
    text: filters.queryPattern ?? filters.queryText ?? "",
    regex: filters.queryPattern !== undefined,
    status: filters.status,
    statKind: filters.statKind,
    application: filters.application ?? "",
    errorText: filters.errorText ?? "",
    resourceGroup: filters.resourceGroup ?? "",
    minDuration: filters.minDurationSec ?? null,
    maxDuration: filters.maxDurationSec ?? null,
    minimums: {
      minCpuSec: filters.minCpuSec ?? null,
      minPeakMemoryKb: size(filters.minPeakMemoryKb, 1024),
      minSpillBytes: size(filters.minSpillBytes, MEGABYTE),
      minDiskReadBytes: size(filters.minDiskReadBytes, MEGABYTE),
      minDiskWriteBytes: size(filters.minDiskWriteBytes, MEGABYTE),
      minPlanCost: filters.minPlanCost ?? null,
    },
    showSystem: filters.showSystem ?? false,
  };
}

function filtersFromDraft(draft: Draft): HistoryFilters {
  const text = (value: string) => value.trim() || undefined;
  const bytes = (value?: number | null) => (value == null ? undefined : megabytesToBytes(value));
  const { minimums } = draft;
  return {
    user: text(draft.user),
    database: text(draft.database),
    queryText: draft.regex ? undefined : text(draft.text),
    // A space at the start or the end is part of the pattern.
    queryPattern: draft.regex ? draft.text || undefined : undefined,
    status: draft.status,
    statKind: draft.statKind,
    application: text(draft.application),
    errorText: text(draft.errorText),
    resourceGroup: text(draft.resourceGroup),
    minDurationSec: draft.minDuration ?? undefined,
    maxDurationSec: draft.maxDuration ?? undefined,
    minCpuSec: minimums.minCpuSec ?? undefined,
    minPeakMemoryKb: minimums.minPeakMemoryKb == null ? undefined : Math.round(minimums.minPeakMemoryKb * 1024),
    minSpillBytes: bytes(minimums.minSpillBytes),
    minDiskReadBytes: bytes(minimums.minDiskReadBytes),
    minDiskWriteBytes: bytes(minimums.minDiskWriteBytes),
    minPlanCost: minimums.minPlanCost ?? undefined,
    showSystem: draft.showSystem,
  };
}

/** Number of filters that are only visible under "More filters". */
function moreFilterCount(filters: HistoryFilters): number {
  return [
    filters.statKind, filters.errorText, filters.resourceGroup, filters.maxDurationSec, filters.minCpuSec,
    filters.minPeakMemoryKb, filters.minSpillBytes, filters.minDiskReadBytes, filters.minDiskWriteBytes, filters.minPlanCost,
  ].filter((value) => value !== undefined).length;
}

function formatTime(value?: string): string {
  if (!value) return "—";
  const parsed = dayjs(value);
  return parsed.isValid() ? parsed.format("YYYY-MM-DD HH:mm:ss") : value;
}

function statKindLabel(kind: string): string {
  if (kind === "SK_AGGREGATED") return "Aggregated";
  if (kind === "SK_PRECISE") return "Precise";
  return kind || "Unknown";
}

function QueryHistoryDetailDrawer({
  query,
  onClose,
}: {
  query: HistoryQuery;
  onClose: () => void;
}) {
  const { mode } = useTheme();
  const { data, loading, error } = useApi(
    () =>
      getQueryHistoryDetail({
        ssid: query.ssid,
        tmId: query.tmId,
        ccnt: query.ccnt,
        collectTime: query.collectTime,
        queryId: query.queryId,
        planId: query.planId,
        statKind: query.statKind,
        aggKey: query.aggKey,
      }),
    [query],
  );
  const detail = data?.query;
  const codeStyle = getCodeBlockStyle(mode);

  return (
    <Drawer
      open
      width={960}
      onClose={onClose}
      title={`Historical Query ${query.ssid}/${query.ccnt}`}
    >
      <ErrorAlert error={error} />
      <Spin spinning={loading}>
        {detail && (
          <>
            <Card title="Query" style={{ marginBottom: 16 }} size="small">
              <Descriptions bordered size="small" column={{ xs: 1, sm: 2, md: 3 }}>
                <Descriptions.Item label="User">{detail.user}</Descriptions.Item>
                <Descriptions.Item label="Database">{detail.database}</Descriptions.Item>
                <Descriptions.Item label="Host">{detail.hostname}</Descriptions.Item>
                <Descriptions.Item label="Status">
                  <QueryStatusBadge status={detail.queryStatus} />
                </Descriptions.Item>
                <Descriptions.Item label="Kind">
                  <Tag color={detail.statKind === "SK_AGGREGATED" ? "purple" : "blue"}>
                    {statKindLabel(detail.statKind)}
                    {detail.statKind === "SK_AGGREGATED" ? ` (${detail.calls} calls)` : ""}
                  </Tag>
                </Descriptions.Item>
                <Descriptions.Item label="Duration">
                  {detail.durationSeconds.toFixed(2)} s
                </Descriptions.Item>
                <Descriptions.Item label="Start">{formatTime(detail.startTime)}</Descriptions.Item>
                <Descriptions.Item label="End">{formatTime(detail.endTime)}</Descriptions.Item>
                <Descriptions.Item label="Query ID">
                  <span className="mono">{detail.queryId}</span>
                </Descriptions.Item>
                <Descriptions.Item label="Plan ID">
                  <span className="mono">{detail.planId}</span>
                </Descriptions.Item>
                <Descriptions.Item label="Resource Group">{detail.rsgName || "—"}</Descriptions.Item>
                <Descriptions.Item label="Query Slices">{detail.querySlices}</Descriptions.Item>
              </Descriptions>
              {detail.errorMessage && (
                <Alert type="error" showIcon style={{ marginTop: 16 }} message="Error" description={detail.errorMessage} />
              )}
              <div style={{ marginTop: 16 }}>
                <Text strong>Query text</Text>
                <pre style={codeStyle}>{detail.queryText || "(empty)"}</pre>
              </div>
            </Card>

            <Card title="Metrics" style={{ marginBottom: 16 }} size="small">
              <Descriptions bordered size="small" column={{ xs: 1, sm: 2, md: 3 }}>
                <Descriptions.Item label="Running time">{detail.totalRunningSeconds.toFixed(2)} s</Descriptions.Item>
                <Descriptions.Item label="User time">{detail.totalUserSeconds.toFixed(2)} s</Descriptions.Item>
                <Descriptions.Item label="Kernel time">{detail.totalKernelSeconds.toFixed(2)} s</Descriptions.Item>
                <Descriptions.Item label="RSS">{formatBytes(detail.totalRss)}</Descriptions.Item>
                <Descriptions.Item label="Virtual size">{formatBytes(detail.totalVsize)}</Descriptions.Item>
                <Descriptions.Item label="Peak memory">{formatBytes(detail.totalVmPeakKb * 1024)}</Descriptions.Item>
                <Descriptions.Item label="Tuples">{detail.totalNtuples.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Loops">{detail.totalNloops.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Tuple count">{detail.totalTupleCount.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Spill">{formatBytes(detail.totalSpillTotalBytes)}</Descriptions.Item>
                <Descriptions.Item label="Spill files">{detail.totalSpillFileCount.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Disk read">{formatBytes(detail.totalReadBytes)}</Descriptions.Item>
                <Descriptions.Item label="Disk write">{formatBytes(detail.totalWriteBytes)}</Descriptions.Item>
                <Descriptions.Item label="Shared blocks hit">{detail.totalSharedBlksHit.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Shared blocks read">{detail.totalSharedBlksRead.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Temp blocks read">{detail.totalTempBlksRead.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Temp blocks written">{detail.totalTempBlksWritten.toLocaleString()}</Descriptions.Item>
                <Descriptions.Item label="Block read time">{detail.totalBlkReadTime.toFixed(2)} s</Descriptions.Item>
                <Descriptions.Item label="Block write time">{detail.totalBlkWriteTime.toFixed(2)} s</Descriptions.Item>
                <Descriptions.Item label="Network sent">{formatBytes(detail.totalSentTotalBytes)}</Descriptions.Item>
                <Descriptions.Item label="Network received">{formatBytes(detail.totalReceiveTotalBytes)}</Descriptions.Item>
                <Descriptions.Item label="Startup time">{detail.totalStartupTime.toFixed(2)} s</Descriptions.Item>
                {detail.statKind === "SK_AGGREGATED" && (
                  <>
                    <Descriptions.Item label="Calls">{detail.calls}</Descriptions.Item>
                    <Descriptions.Item label="Mean time">{formatDurationNs(detail.meanTime)}</Descriptions.Item>
                    <Descriptions.Item label="Min time">{formatDurationNs(detail.minTime)}</Descriptions.Item>
                    <Descriptions.Item label="Max time">{formatDurationNs(detail.maxTime)}</Descriptions.Item>
                    <Descriptions.Item label="Stddev time">{formatDurationNs(detail.stddevTime)}</Descriptions.Item>
                    <Descriptions.Item label="Total time">{formatDurationNs(detail.totalTime)}</Descriptions.Item>
                  </>
                )}
              </Descriptions>
            </Card>

            {query.ssid > 0 && (
              <>
                {!detail.otherCluster && (
                  <QueryLogErrorsCard ssid={query.ssid} ccnt={query.ccnt} start={detail.startTime} end={detail.endTime} />
                )}
                <QueryDiagnosisPanel
                  source={diagnosisSourceFromHistory(detail)}
                  ssid={query.ssid}
                  ccnt={query.ccnt}
                  completed
                />
                <PlanReplayPanel ssid={query.ssid} ccnt={query.ccnt} completed />
              </>
            )}

            <Card title="Plan" style={{ marginBottom: 16 }} size="small">
              {detail.planText ? (
                <PlanText text={detail.planText} database={detail.database} style={codeStyle} />
              ) : (
                <Empty description="No plan text was archived for this query" />
              )}
              {detail.planJson && (
                <>
                  <Text strong>Plan JSON</Text>
                  <pre style={codeStyle}>{detail.planJson}</pre>
                </>
              )}
              {detail.analyzeJson && (
                <>
                  <Text strong>Analyze JSON</Text>
                  <pre style={codeStyle}>{detail.analyzeJson}</pre>
                </>
              )}
            </Card>
          </>
        )}
      </Spin>
    </Drawer>
  );
}

export default function QueryHistoryTab() {
  const { range: globalRange, selection, setCustomRange } = useTimeRange();
  const range = useMemo<[Dayjs, Dayjs]>(
    () => [dayjs(globalRange.from), dayjs(globalRange.to)],
    [globalRange.from, globalRange.to],
  );
  const canViewAll = useCan("viewAll");
  const [searchParams, setSearchParams] = useSearchParams();
  const filterKey = withHistoryFilters(new URLSearchParams(), parseHistoryFilters(searchParams)).toString();
  const filters = useMemo(() => parseHistoryFilters(new URLSearchParams(filterKey)), [filterKey]);
  const [draft, setDraft] = useState(() => draftFromFilters(filters));
  const [moreOpen, setMoreOpen] = useState(() => moreFilterCount(filters) > 0);
  const update = (change: Partial<Draft>) => setDraft((previous) => ({ ...previous, ...change }));
  const usageKey = canViewAll && searchParams.get("usage") === "true"
    ? JSON.stringify(readUsageFilter(searchParams, "usage_"))
    : "";
  const usage = useMemo(() => (usageKey ? (JSON.parse(usageKey) as UsageFilter) : undefined), [usageKey]);
  const [selectedQuery, setSelectedQuery] = useState<HistoryQuery | null>(null);
  const [view, setView] = useState(() => ({
    from: globalRange.from,
    to: globalRange.to,
    page: 1,
    pageSize: 20,
  }));
  const queryParams = useMemo(() => ({ ...filters, ...view, usage }), [filters, view, usage]);

  // The URL can also change without the Search button, for example by a link.
  useEffect(() => {
    setDraft(draftFromFilters(filters));
    if (moreFilterCount(filters) > 0) setMoreOpen(true);
  }, [filters]);

  // Follow the global range only when the user changes the selection (preset
  // or custom range). Live updates advance relative presets every refresh;
  // following those would refetch and jump back to page 1 while the user is
  // paging through the archive. Search re-reads the current window.
  const latestRange = useRef(globalRange);
  latestRange.current = globalRange;
  const selectionKey = `${selection.preset}|${selection.from ?? ""}|${selection.to ?? ""}`;
  const appliedSelectionKey = useRef(selectionKey);
  useEffect(() => {
    if (appliedSelectionKey.current === selectionKey) {
      return;
    }
    appliedSelectionKey.current = selectionKey;
    const { from, to } = latestRange.current;
    setView((previous) => ({ ...previous, from, to, page: 1 }));
  }, [selectionKey]);

  // A link from the Usage page can also arrive while this tab is open.
  const appliedUsageKey = useRef(usageKey);
  useEffect(() => {
    if (appliedUsageKey.current === usageKey) return;
    appliedUsageKey.current = usageKey;
    setView((previous) => ({ ...previous, page: 1 }));
  }, [usageKey]);

  const leaveUsage = () => {
    const next = new URLSearchParams(searchParams);
    next.delete("usage");
    writeUsageFilter(next, {}, "usage_");
    setSearchParams(next, { replace: true });
  };

  const { data, loading, refreshing, error, refresh } = useApi(
    (signal) => getQueryHistory(queryParams, { signal }),
    [queryParams],
  );

  const handleSearch = () => {
    setSearchParams(withHistoryFilters(searchParams, filtersFromDraft(draft)), { replace: true });
    setView((previous) => ({ ...previous, from: globalRange.from, to: globalRange.to, page: 1 }));
  };

  const columns = [
    {
      title: "Start Time",
      dataIndex: "startTime",
      width: 170,
      render: (value: string) => <span className="mono" style={{ whiteSpace: "nowrap" }}>{formatTime(value)}</span>,
    },
    { title: "User", dataIndex: "user", width: 110, ellipsis: true },
    {
      title: "Duration (s)",
      dataIndex: "durationSeconds",
      width: 110,
      render: (value: number) => (value ?? 0).toFixed(2),
    },
    {
      title: "Status",
      dataIndex: "queryStatus",
      width: 110,
      render: (value: string) => <QueryStatusBadge status={value ?? ""} />,
    },
    {
      title: "Query",
      dataIndex: "queryText",
      width: 360,
      ellipsis: true,
      render: (value: string) => (
        <span className="mono truncate" title={value}>
          {value}
        </span>
      ),
    },
    {
      title: "Error",
      dataIndex: "errorMessage",
      width: 200,
      ellipsis: true,
      render: (value: string) => <span title={value}>{value || "—"}</span>,
    },
    { title: "Database", dataIndex: "database", width: 120, ellipsis: true },
    {
      title: "Kind",
      dataIndex: "statKind",
      width: 120,
      render: (value: string, row: HistoryQuery) => (
        <Tag color={value === "SK_AGGREGATED" ? "purple" : "blue"}>
          {statKindLabel(value)}
          {value === "SK_AGGREGATED" ? ` (${row.calls})` : ""}
        </Tag>
      ),
    },
    {
      title: "Actions",
      key: "actions",
      fixed: "right" as const,
      width: 90,
      render: (_: unknown, row: HistoryQuery) => (
        <Button type="link" size="small" onClick={() => setSelectedQuery(row)}>
          Details
        </Button>
      ),
    },
  ];

  return (
    <div>
      <ErrorAlert error={error} />
      {data && !data.available ? (
        <Alert
          type="info"
          showIcon
          message="Query history is not configured"
          description={data.message}
        />
      ) : (
        <>
          {usage && (
            <Alert
              type="info"
              showIcon
              closable
              onClose={leaveUsage}
              style={{ marginBottom: 16 }}
              message={`Queries from the Usage page${USAGE_FILTERS.filter((name) => usage[name] !== undefined)
                .map((name) => `, ${groupLabels[name].toLowerCase()}: ${usageName(name, usage[name] ?? "")}`).join("")}`}
              description="Shows the queries that finished in the time range, also those of system users and those that queries ran inside functions. Short queries are combined: one row can stand for many calls. Close this box for a normal search."
            />
          )}
          <Card style={{ marginBottom: 16 }}>
            <Space wrap align="center">
              <RangePicker
                showTime
                allowClear={false}
                value={range}
                onChange={(values) => {
                  if (values?.[0] && values?.[1]) {
                    setCustomRange(values[0].toISOString(), values[1].toISOString());
                  }
                }}
                style={{ width: 360 }}
              />
              {canViewAll && (
                <Input
                  allowClear
                  placeholder="User contains"
                  value={draft.user}
                  onChange={(event) => update({ user: event.target.value })}
                  onPressEnter={handleSearch}
                  style={{ width: 150 }}
                />
              )}
              <Input
                allowClear
                placeholder="Database contains"
                value={draft.database}
                onChange={(event) => update({ database: event.target.value })}
                onPressEnter={handleSearch}
                style={{ width: 170 }}
              />
              <Space.Compact>
                <Select
                  aria-label="How to match the query text"
                  value={draft.regex}
                  onChange={(regex) => update({ regex })}
                  options={[
                    { label: "Text contains", value: false },
                    { label: "Text matches regex", value: true },
                  ]}
                  popupMatchSelectWidth={false}
                  style={{ width: 170 }}
                />
                <Tooltip title={draft.regex ? "RE2 syntax, case-sensitive. Start with (?i) to ignore the case." : undefined}>
                  <Input
                    allowClear
                    aria-label="Query text"
                    placeholder={draft.regex ? "^insert into .*_tmp" : "Query text"}
                    className={draft.regex ? "mono" : undefined}
                    maxLength={draft.regex ? MAX_PATTERN_LENGTH : undefined}
                    value={draft.text}
                    onChange={(event) => update({ text: event.target.value })}
                    onPressEnter={handleSearch}
                    style={{ width: 260 }}
                  />
                </Tooltip>
              </Space.Compact>
              <Tooltip title="Found only for sessions that were open when Command Center sampled the sessions, every minute by default.">
                <Input
                  allowClear
                  placeholder="Application contains"
                  value={draft.application}
                  onChange={(event) => update({ application: event.target.value })}
                  onPressEnter={handleSearch}
                  style={{ width: 180 }}
                />
              </Tooltip>
              <Select
                allowClear
                placeholder="Any status"
                value={draft.status}
                onChange={(status) => update({ status })}
                options={queryStatusOptions}
                style={{ width: 130 }}
              />
              <InputNumber
                min={0}
                placeholder="Min duration (s)"
                value={draft.minDuration}
                onChange={(minDuration) => update({ minDuration })}
                onPressEnter={handleSearch}
                style={{ width: 150 }}
              />
              {moreOpen && (
                <>
                  <InputNumber
                    min={0}
                    placeholder="Max duration (s)"
                    value={draft.maxDuration}
                    onChange={(maxDuration) => update({ maxDuration })}
                    onPressEnter={handleSearch}
                    style={{ width: 150 }}
                  />
                  <Input
                    allowClear
                    placeholder="Error contains"
                    value={draft.errorText}
                    onChange={(event) => update({ errorText: event.target.value })}
                    onPressEnter={handleSearch}
                    style={{ width: 180 }}
                  />
                  <Input
                    allowClear
                    placeholder="Resource group contains"
                    value={draft.resourceGroup}
                    onChange={(event) => update({ resourceGroup: event.target.value })}
                    onPressEnter={handleSearch}
                    style={{ width: 200 }}
                  />
                  <Select
                    allowClear
                    placeholder="Any kind"
                    value={draft.statKind}
                    onChange={(statKind) => update({ statKind })}
                    options={statKindOptions}
                    style={{ width: 140 }}
                  />
                  {minimumFields.map(({ key, placeholder }) => (
                    <InputNumber
                      key={key}
                      min={0}
                      placeholder={placeholder}
                      value={draft.minimums[key]}
                      onChange={(value) => update({ minimums: { ...draft.minimums, [key]: value } })}
                      onPressEnter={handleSearch}
                      style={{ width: 180 }}
                    />
                  ))}
                </>
              )}
              <Switch
                checked={draft.showSystem}
                onChange={(showSystem) => update({ showSystem })}
                checkedChildren="System"
                unCheckedChildren="System"
              />
              <Button icon={<FilterOutlined />} aria-expanded={moreOpen} onClick={() => setMoreOpen(!moreOpen)}>
                {moreOpen ? "Fewer filters" : "More filters"}
                {!moreOpen && moreFilterCount(filters) > 0 ? ` (${moreFilterCount(filters)} set)` : ""}
              </Button>
              <Button type="primary" icon={<SearchOutlined />} onClick={handleSearch} loading={loading || refreshing}>
                Search
              </Button>
              <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
                Refresh
              </Button>
              <ExportButton urlFor={(format) => historyExportUrl(queryParams, format)} />
            </Space>
          </Card>

          <Card
            title={`Archived queries${data && !error ? ` (${data.total})` : ""}`}
            extra={
              <Text type="secondary">
                {data?.available ? "ClickHouse archive" : ""}
              </Text>
            }
          >
            <Table
              loading={loading || refreshing}
              // After an error the old rows belong to other filters.
              dataSource={error ? [] : (data?.queries ?? [])}
              columns={columns}
              size="small"
              rowKey={(row) =>
                `${row.ssid}-${row.tmId}-${row.ccnt}-${row.collectTime}-${row.statKind}-${row.queryId}-${row.planId}-${row.aggKey}`
              }
              scroll={{ x: 1400 }}
              locale={{ emptyText: <Empty description={error ? "The search failed" : "No archived queries match these filters"} /> }}
              pagination={{
                current: view.page,
                pageSize: view.pageSize,
                total: error ? 0 : (data?.total ?? 0),
                showSizeChanger: true,
                showTotal: (total: number) => `${total} archived queries`,
                onChange: (page, pageSize) => {
                  setView((previous) => ({ ...previous, page, pageSize }));
                },
              }}
            />
          </Card>
        </>
      )}
      {selectedQuery && (
        <QueryHistoryDetailDrawer
          query={selectedQuery}
          onClose={() => setSelectedQuery(null)}
        />
      )}
    </div>
  );
}
