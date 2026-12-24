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
import dayjs, { type Dayjs } from "dayjs";
import { useSearchParams } from "react-router-dom";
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
  Typography,
} from "antd";
import { ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import {
  getQueryHistory,
  getQueryHistoryDetail,
  historyExportUrl,
  type HistoryQuery,
  type QueryHistoryParams,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import ExportButton from "../components/ExportButton";
import PlanText from "../components/PlanText";
import PlanReplayPanel from "../components/PlanReplayPanel";
import QueryDiagnosisPanel from "../components/QueryDiagnosisPanel";
import { diagnosisSourceFromHistory } from "../diagnosis";
import QueryStatusBadge from "../components/QueryStatusBadge";
import { useTheme } from "../contexts/ThemeContext";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { getCodeBlockStyle } from "../theme";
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

/** Convert the entered values, sizes in MB, to the units the API uses. */
function minimumParams(values: Partial<Record<MinimumKey, number | null>>): QueryHistoryParams {
  const bytes = (value?: number | null) => (value == null ? undefined : megabytesToBytes(value));
  return {
    minCpuSec: values.minCpuSec ?? undefined,
    minPeakMemoryKb: values.minPeakMemoryKb == null ? undefined : Math.round(values.minPeakMemoryKb * 1024),
    minSpillBytes: bytes(values.minSpillBytes),
    minDiskReadBytes: bytes(values.minDiskReadBytes),
    minDiskWriteBytes: bytes(values.minDiskWriteBytes),
    minPlanCost: values.minPlanCost ?? undefined,
  };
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
  const usageKey = canViewAll && searchParams.get("usage") === "true"
    ? JSON.stringify(readUsageFilter(searchParams, "usage_"))
    : "";
  const usage = useMemo(() => (usageKey ? (JSON.parse(usageKey) as UsageFilter) : undefined), [usageKey]);
  const [userFilter, setUserFilter] = useState("");
  const [databaseFilter, setDatabaseFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<string | undefined>();
  const [kindFilter, setKindFilter] = useState<string | undefined>();
  const [queryTextFilter, setQueryTextFilter] = useState("");
  const [minDuration, setMinDuration] = useState<number | null>(null);
  const [maxDuration, setMaxDuration] = useState<number | null>(null);
  const [resourceGroup, setResourceGroup] = useState("");
  const [minimums, setMinimums] = useState<Partial<Record<MinimumKey, number | null>>>({});
  const [showSystem, setShowSystem] = useState(false);
  const [selectedQuery, setSelectedQuery] = useState<HistoryQuery | null>(null);
  const [queryParams, setQueryParams] = useState<QueryHistoryParams>(() => ({
    from: globalRange.from,
    to: globalRange.to,
    showSystem: false,
    usage,
    page: 1,
    pageSize: 20,
  }));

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
    setQueryParams((previous) => ({ ...previous, from, to, page: 1 }));
  }, [selectionKey]);

  // A link from the Usage page can also arrive while this tab is open.
  const appliedUsageKey = useRef(usageKey);
  useEffect(() => {
    if (appliedUsageKey.current === usageKey) return;
    appliedUsageKey.current = usageKey;
    setQueryParams((previous) => ({ ...previous, usage, page: 1 }));
  }, [usageKey, usage]);

  const leaveUsage = () => {
    const next = new URLSearchParams(searchParams);
    next.delete("usage");
    writeUsageFilter(next, {}, "usage_");
    setSearchParams(next, { replace: true });
  };

  const { data, loading, refreshing, error, refresh } = useApi(
    () => getQueryHistory(queryParams),
    [queryParams],
  );

  const handleSearch = () => {
    setQueryParams({
      from: globalRange.from,
      to: globalRange.to,
      user: userFilter.trim() || undefined,
      database: databaseFilter.trim() || undefined,
      status: statusFilter,
      statKind: kindFilter,
      queryText: queryTextFilter.trim() || undefined,
      minDurationSec: minDuration ?? undefined,
      maxDurationSec: maxDuration ?? undefined,
      resourceGroup: resourceGroup.trim() || undefined,
      ...minimumParams(minimums),
      showSystem,
      usage,
      page: 1,
      pageSize: queryParams.pageSize ?? 20,
    });
  };

  const columns = [
    {
      title: "Start Time",
      dataIndex: "startTime",
      width: 170,
      render: (value: string) => <span className="mono" style={{ whiteSpace: "nowrap" }}>{formatTime(value)}</span>,
    },
    { title: "User", dataIndex: "user", width: 120, ellipsis: true },
    { title: "Database", dataIndex: "database", width: 130, ellipsis: true },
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
      title: "Query",
      dataIndex: "queryText",
      width: 420,
      ellipsis: true,
      render: (value: string) => (
        <span className="mono truncate" title={value}>
          {value}
        </span>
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
                  value={userFilter}
                  onChange={(event) => setUserFilter(event.target.value)}
                  onPressEnter={handleSearch}
                  style={{ width: 150 }}
                />
              )}
              <Input
                allowClear
                placeholder="Database contains"
                value={databaseFilter}
                onChange={(event) => setDatabaseFilter(event.target.value)}
                onPressEnter={handleSearch}
                style={{ width: 170 }}
              />
              <Input
                allowClear
                placeholder="Query text contains"
                value={queryTextFilter}
                onChange={(event) => setQueryTextFilter(event.target.value)}
                onPressEnter={handleSearch}
                style={{ width: 220 }}
              />
              <Select
                allowClear
                placeholder="Any status"
                value={statusFilter}
                onChange={setStatusFilter}
                options={queryStatusOptions}
                style={{ width: 130 }}
              />
              <Select
                allowClear
                placeholder="Any kind"
                value={kindFilter}
                onChange={setKindFilter}
                options={statKindOptions}
                style={{ width: 140 }}
              />
              <InputNumber
                min={0}
                placeholder="Min duration (s)"
                value={minDuration}
                onChange={(value) => setMinDuration(value)}
                style={{ width: 150 }}
              />
              <InputNumber
                min={0}
                placeholder="Max duration (s)"
                value={maxDuration}
                onChange={(value) => setMaxDuration(value)}
                style={{ width: 150 }}
              />
              <Input
                allowClear
                placeholder="Resource group contains"
                value={resourceGroup}
                onChange={(event) => setResourceGroup(event.target.value)}
                onPressEnter={handleSearch}
                style={{ width: 200 }}
              />
              {minimumFields.map(({ key, placeholder }) => (
                <InputNumber
                  key={key}
                  min={0}
                  placeholder={placeholder}
                  value={minimums[key]}
                  onChange={(value) => setMinimums((previous) => ({ ...previous, [key]: value }))}
                  onPressEnter={handleSearch}
                  style={{ width: 180 }}
                />
              ))}
              <Space size={4}>
                <Switch
                  checked={showSystem}
                  onChange={setShowSystem}
                  checkedChildren="System"
                  unCheckedChildren="System"
                />
              </Space>
              <Button type="primary" icon={<SearchOutlined />} onClick={handleSearch} loading={loading}>
                Search
              </Button>
              <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
                Refresh
              </Button>
              <ExportButton urlFor={(format) => historyExportUrl(queryParams, format)} />
            </Space>
          </Card>

          <Card
            title={`Archived queries${data ? ` (${data.total})` : ""}`}
            extra={
              <Text type="secondary">
                {data?.available ? "ClickHouse archive" : ""}
              </Text>
            }
          >
            <Table
              loading={loading}
              dataSource={data?.queries ?? []}
              columns={columns}
              size="small"
              rowKey={(row) =>
                `${row.ssid}-${row.tmId}-${row.ccnt}-${row.collectTime}-${row.statKind}-${row.queryId}-${row.planId}-${row.aggKey}`
              }
              scroll={{ x: 1500 }}
              locale={{ emptyText: <Empty description="No archived queries match these filters" /> }}
              pagination={{
                current: queryParams.page ?? 1,
                pageSize: queryParams.pageSize ?? 20,
                total: data?.total ?? 0,
                showSizeChanger: true,
                showTotal: (total: number) => `${total} archived queries`,
                onChange: (page, pageSize) => {
                  setQueryParams((prev) => ({ ...prev, page, pageSize }));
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
