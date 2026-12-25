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

import { useResourceManager } from "../hooks/useResourceManager";
import ResourceManagerNotice from "../components/ResourceManagerNotice";
import { useState, useCallback, useEffect } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Table, Card, Typography, Button, Space, Input, InputNumber, Select, message, Tabs, Tooltip } from "antd";
import { ReloadOutlined, StopOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import {
  getQueries,
  queriesExportUrl,
  terminateQueries,
  terminateQuery,
  MAX_BATCH_CANCEL,
  type QueryInfo,
  type GetQueriesParams,
} from "../api/client";
import { reportCancelError, summarizeCancelResults } from "../cancelQuery";
import { formatBytes, formatDuration, megabytesToBytes } from "../format";
import { confirmWithReason } from "../components/confirmWithReason";
import ErrorAlert from "../components/ErrorAlert";
import ExportButton from "../components/ExportButton";
import OwnSessionsSwitch, { useShowOwn, hiddenOwnText } from "../components/OwnSessionsSwitch";
import QueryStatusBadge from "../components/QueryStatusBadge";
import PlanCheckerTab from "./PlanCheckerTab";
import QueryHistoryTab from "./QueryHistoryTab";
import { useCan, useCanCancelQueryOf } from "../hooks/useCan";

const { Title, Text } = Typography;
const { Search } = Input;

function queryRowKey(query: QueryInfo): string {
  return `${query.queryKey?.ssid ?? 0}-${query.queryKey?.ccnt ?? 0}`;
}

function isRunningQuery(status: string): boolean {
  return status === "QUERY_STATUS_SUBMIT" ||
    status === "QUERY_STATUS_START" ||
    status === "QUERY_STATUS_CANCELLING";
}

function RunningQueriesPage() {
  const resourceManager = useResourceManager();
  const { usesResourceGroups } = resourceManager;
  const navigate = useNavigate();
  const [params, setParams] = useState<GetQueriesParams>({
    pageSize: 50,
  });
  const [filterUser, setFilterUser] = useState("");
  const [filterDatabase, setFilterDatabase] = useState("");
  const [filterRsg, setFilterRsg] = useState("");
  const [activity, setActivity] = useState<string | undefined>();
  const [minDuration, setMinDuration] = useState<number | null>(null);
  const [minSpillMb, setMinSpillMb] = useState<number | null>(null);
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const showOwn = useShowOwn();
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<Record<number, string>>({ 1: "" });

  const resetPagination = useCallback(() => {
    setPage(1);
    setPageTokens({ 1: "" });
  }, []);

  const buildParams = useCallback((): GetQueriesParams => {
    const filters: Record<string, string> = {};
    if (filterUser) filters["filter_user"] = filterUser;
    if (filterDatabase) filters["filter_database"] = filterDatabase;
    if (filterRsg) filters["filter_rsgname"] = filterRsg;
    if (activity) filters["activity"] = activity;
    if (minDuration) filters["min_duration_sec"] = String(minDuration);
    if (minSpillMb) filters["min_spill_bytes"] = String(megabytesToBytes(minSpillMb));
    return { ...params, showOwn, pageToken: pageTokens[page] ?? "", filters };
  }, [params, showOwn, filterUser, filterDatabase, filterRsg, activity, minDuration, minSpillMb, page, pageTokens]);

  const filtered = Boolean(filterUser || filterDatabase || filterRsg || activity || minDuration || minSpillMb);
  const canCancel = useCan("cancel");
  const canCancelQueryOf = useCanCancelQueryOf();
  const canViewAll = useCan("viewAll");
  const { data, loading, error, refresh } = useApi(
    (signal) => getQueries(buildParams(), { signal }),
    [params, showOwn, filterUser, filterDatabase, filterRsg, activity, minDuration, minSpillMb, page, pageTokens],
  );

  useEffect(() => {
    const nextToken = data?.nextPageToken;
    if (!nextToken) return;
    setPageTokens((prev) => {
      if (prev[page + 1] === nextToken) return prev;
      return { ...prev, [page + 1]: nextToken };
    });
  }, [data?.nextPageToken, page]);

  const handleTerminate = (ssid: number, ccnt: number) => {
    confirmWithReason({
      title: "Cancel query",
      content: `Cancel query ${ssid}/${ccnt}? The query stops; the session stays connected.`,
      okText: "Cancel query",
      cancelText: "Keep running",
      onOk: async (reason) => {
        try {
          await terminateQuery(ssid, ccnt, reason);
          message.success("Cancel request sent");
          refresh();
        } catch (err) {
          reportCancelError(err, refresh, message);
        }
      },
    });
  };

  // Only rows on screen count as selected, so a query that ended or moved to
  // another page is never cancelled unseen.
  const selectedQueries = (data?.queries ?? []).filter(
    (query) => query.queryKey && isRunningQuery(query.status) && canCancelQueryOf(query.user) && selectedKeys.includes(queryRowKey(query)),
  );

  const handleTerminateSelected = () => {
    const keys = selectedQueries.flatMap((query) =>
      query.queryKey ? [{ ssid: query.queryKey.ssid, ccnt: query.queryKey.ccnt }] : [],
    );
    confirmWithReason({
      title: `Cancel ${keys.length} ${keys.length === 1 ? "query" : "queries"}`,
      content: "The selected queries stop; their sessions stay connected.",
      okText: "Cancel selected",
      cancelText: "Keep running",
      onOk: async (reason) => {
        try {
          const summary = summarizeCancelResults((await terminateQueries(keys, reason)).results);
          if (summary.ok) {
            message.success(summary.text);
          } else {
            message.warning(summary.text);
          }
          setSelectedKeys([]);
          refresh();
        } catch (err) {
          message.error(`Failed: ${err instanceof Error ? err.message : String(err)}`);
        }
      },
    });
  };

  const columns = [
    {
      title: "SSID/CCNT",
      fixed: "left" as const,
      render: (_: unknown, r: QueryInfo) => (
        <Button
          type="link"
          className="mono"
          onClick={() =>
            navigate(`/query/${r.queryKey?.ssid ?? 0}/${r.queryKey?.ccnt ?? 0}`)
          }
        >
          {r.queryKey?.ssid}/{r.queryKey?.ccnt}
        </Button>
      ),
      width: 120,
    },
    {
      title: "Query Text",
      dataIndex: "queryText",
      ellipsis: true,
      render: (v: string) => (
        <span className="mono truncate" title={v}>
          {v}
        </span>
      ),
    },
    { title: "User", dataIndex: "user", width: 120, ellipsis: true },
    { title: "Database", dataIndex: "database", width: 120, ellipsis: true },
    {
      title: "Status",
      dataIndex: "status",
      width: 120,
      render: (v: string) => <QueryStatusBadge status={v ?? ""} />,
    },
    {
      title: "Duration (s)",
      dataIndex: "queryDurationSeconds",
      width: 110,
      render: (v: number) => (v ?? 0).toFixed(1),
      sorter: (a: QueryInfo, b: QueryInfo) =>
        (a.queryDurationSeconds ?? 0) - (b.queryDurationSeconds ?? 0),
    },
    ...(usesResourceGroups ? [
      { title: "Resource Group", dataIndex: "rsgName", width: 140, ellipsis: true },
    ] : []),
    ...(data?.queries?.some((query) => query.queryTags) ? [
      { title: "Tags", dataIndex: "queryTags", width: 160, ellipsis: true },
    ] : []),
    {
      title: "Queued",
      dataIndex: "queuedSeconds",
      width: 110,
      render: (v: number | null) => formatDuration(v),
    },
    {
      title: "Spill",
      dataIndex: "spillBytes",
      width: 100,
      render: (v: number) => formatBytes(v ?? 0),
      sorter: (a: QueryInfo, b: QueryInfo) => (a.spillBytes ?? 0) - (b.spillBytes ?? 0),
    },
    { title: "Host", dataIndex: "host", width: 140, ellipsis: true },
    { title: "PID", dataIndex: "pid", width: 80 },
    { title: "Session State", dataIndex: "state", width: 120, ellipsis: true },
    { title: "Query Start", dataIndex: "queryStart", width: 180, ellipsis: true },
    { title: "Wait Event Type", dataIndex: "waitEventType", width: 140, ellipsis: true },
    { title: "Wait Event", dataIndex: "waitEvent", width: 140, ellipsis: true },
    { title: "Query Level", dataIndex: "runningQueryLevel", width: 100 },
    { title: "Query Slices", dataIndex: "runningQuerySlices", width: 110 },
    { title: "Query Error", dataIndex: "runningQueryError", width: 160, ellipsis: true },
    {
      title: "Session ID",
      dataIndex: ["sessionKey", "sessId"],
      width: 110,
      render: (v: string) => (
        <Button
          type="link"
          className="mono"
          onClick={() => navigate(`/session/${v}`)}
        >
          {v}
        </Button>
      ),
    },
    {
      title: "Actions",
      key: "actions",
      fixed: "right" as const,
      width: 100,
      render: (_: unknown, r: QueryInfo) =>
        isRunningQuery(r.status) && canCancelQueryOf(r.user) ? (
          <Tooltip title={r.queryKey ? undefined : "Query key not reported yet"}>
            <Button
              danger
              size="small"
              icon={<StopOutlined />}
              disabled={!r.queryKey}
              onClick={() => {
                if (r.queryKey) handleTerminate(r.queryKey.ssid, r.queryKey.ccnt);
              }}
            >
              Cancel
            </Button>
          </Tooltip>
        ) : (
          <Text type="secondary">—</Text>
        ),
    },
  ];

  return (
    <div>
      <ResourceManagerNotice mode={resourceManager.data?.resourceManager} error={resourceManager.error} />
      <ErrorAlert error={error} />

      <Card style={{ marginBottom: 16 }}>
        <Space wrap>
          {canViewAll && (
            <Search
              placeholder="Filter by user"
              allowClear
              onSearch={(v) => {
                setFilterUser(v);
                resetPagination();
              }}
              style={{ width: 180 }}
            />
          )}
          <Search
            placeholder="Filter by database"
            allowClear
            onSearch={(v) => {
              setFilterDatabase(v);
              resetPagination();
            }}
            style={{ width: 200 }}
          />
          {usesResourceGroups && (
            <Search
              placeholder="Filter by resource group"
              allowClear
              onSearch={(v) => {
                setFilterRsg(v.trim());
                resetPagination();
              }}
              style={{ width: 210 }}
            />
          )}
          <Select
            allowClear
            placeholder="Any state"
            value={activity}
            onChange={(v) => {
              setActivity(v);
              resetPagination();
            }}
            options={[
              { label: "Running", value: "running" },
              { label: "Queued", value: "queued" },
              { label: "Blocked", value: "blocked" },
            ]}
            style={{ width: 130 }}
          />
          <InputNumber
            min={0}
            placeholder="Min duration (s)"
            value={minDuration}
            onChange={(v) => {
              setMinDuration(v);
              resetPagination();
            }}
            style={{ width: 150 }}
          />
          <InputNumber
            min={0}
            placeholder="Min spill (MB)"
            value={minSpillMb}
            onChange={(v) => {
              setMinSpillMb(v);
              resetPagination();
            }}
            style={{ width: 140 }}
          />
          {canViewAll && (
            <OwnSessionsSwitch
              noun="query"
              hidden={data?.hiddenOwn ?? 0}
              onChange={resetPagination}
            />
          )}
          <Button icon={<ReloadOutlined />} onClick={refresh}>
            Refresh
          </Button>
          <ExportButton urlFor={(format) => queriesExportUrl(buildParams(), format)} />
          {canCancel && (
            <Button
              danger
              icon={<StopOutlined />}
              disabled={selectedQueries.length === 0 || selectedQueries.length > MAX_BATCH_CANCEL}
              onClick={handleTerminateSelected}
            >
              Cancel selected{selectedQueries.length > 0 ? ` (${selectedQueries.length})` : ""}
            </Button>
          )}
        </Space>
      </Card>

      <Card>
        <Table
          loading={loading}
          dataSource={data?.queries ?? []}
          columns={canCancel ? columns : columns.filter((column) => column.key !== "actions")}
          rowKey={queryRowKey}
          rowSelection={canCancel ? {
            selectedRowKeys: selectedQueries.map(queryRowKey),
            onChange: (keys) => setSelectedKeys(keys.map(String)),
            getCheckboxProps: (query) => ({ disabled: !query.queryKey || !isRunningQuery(query.status) || !canCancelQueryOf(query.user) }),
          } : undefined}
          size="small"
          pagination={{
            current: page,
            total: Number(data?.totalCount ?? 0),
            pageSize: params.pageSize ?? 50,
            showSizeChanger: true,
            showTotal: (total: number) => `${total} queries`,
            onChange: (nextPage, nextPageSize) => {
              if (nextPageSize !== (params.pageSize ?? 50)) {
                setParams((p) => ({ ...p, pageSize: nextPageSize }));
                resetPagination();
                return;
              }
              if (nextPage === 1 || pageTokens[nextPage] !== undefined) {
                setPage(nextPage);
              } else {
                message.info("Please move to pages sequentially.");
              }
            },
          }}
          scroll={{ x: 2400 }}
          locale={{
            emptyText: filtered
              ? "No running queries match these filters."
              : data?.hiddenOwn
                ? `No other queries are currently running. ${hiddenOwnText(data.hiddenOwn, "query")}.`
                : "No queries are currently running.",
          }}
        />
      </Card>
    </div>
  );
}

export default function QueriesPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab");
  const activeTab = tab === "history" || tab === "plan-checker" ? tab : "running";

  const handleTabChange = (key: string) => {
    const next = new URLSearchParams(searchParams);
    if (key === "running") {
      next.delete("tab");
    } else {
      next.set("tab", key);
    }
    setSearchParams(next, { replace: true });
  };

  return (
    <div>
      <Title level={3}>Queries</Title>
      <Tabs
        activeKey={activeTab}
        onChange={handleTabChange}
        items={[
          { key: "running", label: "Running", children: <RunningQueriesPage /> },
          { key: "history", label: "History", children: <QueryHistoryTab /> },
          { key: "plan-checker", label: "Plan checker", children: <PlanCheckerTab /> },
        ]}
      />
    </div>
  );
}
