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

import { useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Alert, Button, Card, Collapse, Empty, Progress, Segmented, Select, Space, Table, Tabs, Tag, Tooltip, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { ReloadOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import {
  getUsage,
  readUsageFilter,
  usageExportUrl,
  writeUsageFilter,
  writeUsageLink,
  USAGE_FILTERS,
  type UsageDay,
  type UsageFilter,
  type UsageGroupBy,
  type UsageParams,
  type UsageReport,
  type UsageRow,
} from "../api/usage";
import ErrorAlert from "../components/ErrorAlert";
import ExportButton from "../components/ExportButton";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { formatPercent } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { formatTimeRangeWindow, writeTimeRangeParams } from "../timeRange";
import {
  browserTimezone,
  calendarRange,
  calendarRanges,
  changePercent,
  formatChange,
  groupLabels,
  groupOptions,
  metricInfo,
  rowFilter,
  sharePercent,
  usageMetrics,
  usageName,
} from "../usage";
import UsageReportsTab from "./UsageReportsTab";

const { Title, Text } = Typography;

function DayBars({ days, metric }: { days: UsageDay[]; metric: (typeof usageMetrics)[number] }) {
  const highest = Math.max(...days.map((day) => day[metric.key]), 0);
  const labelEvery = Math.ceil(days.length / 10);
  return (
    <Card size="small" title={`${metric.label} per day`} style={{ marginBottom: 16 }}
      extra={highest > 0 && <Text type="secondary">Highest day: {metric.format(highest)}</Text>}
    >
      <div role="img" aria-label={`${metric.label} per day, ${days.length} days, highest ${metric.format(highest)}`}
        style={{ display: "flex", alignItems: "flex-end", gap: days.length > 60 ? 1 : 4, height: 110 }}
      >
        {days.map((day) => (
          <Tooltip key={day.date} title={`${dayjs(day.date).format("ddd, D MMM YYYY")}: ${metric.format(day[metric.key])}`}>
            <div style={{ flex: 1, height: "100%", display: "flex", alignItems: "flex-end" }}>
              <div style={{
                width: "100%",
                maxWidth: 64,
                margin: "0 auto",
                height: highest > 0 ? `${(100 * day[metric.key]) / highest}%` : 0,
                minHeight: day[metric.key] > 0 ? 2 : 0,
                background: "var(--cc-primary)",
                borderRadius: "2px 2px 0 0",
              }} />
            </div>
          </Tooltip>
        ))}
      </div>
      <div aria-hidden="true" style={{ display: "flex", gap: days.length > 60 ? 1 : 4, borderTop: "1px solid var(--cc-border)", paddingTop: 4 }}>
        {days.map((day, index) => (
          <div key={day.date} style={{ flex: 1, minWidth: 0, display: "flex", justifyContent: "center" }}>
            {index % labelEvery === 0 && (
              <Text type="secondary" style={{ fontSize: 11, whiteSpace: "nowrap" }}>{dayjs(day.date).format("D MMM")}</Text>
            )}
          </div>
        ))}
      </div>
    </Card>
  );
}

function Totals({ report }: { report: UsageReport }) {
  return (
    <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
      {usageMetrics.map((metric) => {
        const previous = report.previousTotal[metric.key];
        const change = report.previousComplete ? changePercent(report.total[metric.key], previous) : null;
        return (
          <Card key={metric.key} size="small">
            <Tooltip title={metric.hint}><Text type="secondary" style={{ fontSize: 12 }}>{metric.label}</Text></Tooltip>
            <div style={{ fontSize: 20, fontWeight: 600 }}>{metric.format(report.total[metric.key])}</div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {report.previousComplete
                ? `${change === null ? "" : `${formatChange(change)}, `}before ${metric.format(previous)}`
                : "No comparison"}
            </Text>
          </Card>
        );
      })}
    </div>
  );
}

function Notes({ report }: { report: UsageReport }) {
  const incomplete = dayjs(report.completeUntil).isBefore(report.to);
  const lateStart = report.archiveFrom !== null && dayjs(report.archiveFrom).isAfter(report.from);
  const time = (value: string) => dayjs(value).format("YYYY-MM-DD HH:mm");
  return (
    <Space direction="vertical" size={8} style={{ width: "100%", marginBottom: 16 }}>
      {lateStart && (
        <Alert type="warning" showIcon message={`The query history of this cluster starts at ${time(report.archiveFrom ?? "")}, inside this period. Earlier queries are missing.`} />
      )}
      {report.legacyQueries > 0 && (
        <Alert type="warning" showIcon
          message={`${report.legacyQueries.toLocaleString()} of these queries were recorded by an older version of Command Center`}
          description="Their application and queue time are unknown, and CPU time inside functions can be counted twice."
        />
      )}
      <Text type="secondary">
        Finished queries only, in the period in which they ended.
        {incomplete && ` Short queries can be missing after ${time(report.completeUntil)}: they reach the history with a delay.`}
        {report.running !== null && report.running > 0 && ` ${report.running.toLocaleString()} ${report.running === 1 ? "query is" : "queries are"} running now and not counted yet.`}
        {report.previousComplete
          ? ` Compared with ${formatTimeRangeWindow(report.previousFrom, report.from)}.`
          : " There is no comparison, because the history does not cover the previous period."}
      </Text>
      <Collapse ghost size="small" items={[{
        key: "how",
        label: "What is not in these numbers",
        children: (
          <ul style={{ margin: 0, paddingLeft: 20 }}>
            <li>Queries that ran while Command Center or its agent on a host was down. Short queries of the last minutes before a restart can also be missing.</li>
            <li>Utility statements such as VACUUM or CREATE TABLE, and queries that fail while they are planned: the database does not report them.</li>
            <li>The application of sessions that end within about 2 seconds. They are in the row &quot;Not recorded&quot;.</li>
            <li>Command Center&apos;s own monitoring queries are included, under its database role.</li>
          </ul>
        ),
      }]} />
    </Space>
  );
}

function UsageOverview() {
  const [searchParams, setSearchParams] = useSearchParams();
  const { range, selection, setCustomRange, refreshWindow } = useTimeRange();
  // Relative ranges move with every live update. The report is only read again
  // after a new selection or on Refresh.
  const latestRange = useRef(range);
  latestRange.current = range;
  const selectionKey = `${selection.preset}|${selection.from ?? ""}|${selection.to ?? ""}`;
  const [reading, setReading] = useState(0);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const period = useMemo(() => ({ from: latestRange.current.from, to: latestRange.current.to }), [selectionKey, reading]);

  const groupParam = searchParams.get("group_by") as UsageGroupBy | null;
  const groupBy = groupParam && groupParam in groupLabels ? groupParam : "role";
  const sort = searchParams.get("sort") ?? "cpuSeconds";
  const order = searchParams.get("order") === "asc" ? "asc" : "desc";
  const page = Math.max(1, Number(searchParams.get("page")) || 1);
  const metric = metricInfo(sort) ?? usageMetrics[0]!;
  const filterKey = JSON.stringify(readUsageFilter(searchParams));
  const params = useMemo<UsageParams>(
    () => ({ ...period, timezone: browserTimezone, groupBy, filter: JSON.parse(filterKey) as UsageFilter, sort, order, page }),
    [period, groupBy, filterKey, sort, order, page],
  );
  const { filter } = params;
  const { data, loading: firstLoad, refreshing, error } = useApi(
    async (signal) => ({ params, response: await getUsage(params, { signal }) }),
    [params],
  );
  const response = data?.response;
  // The numbers of another period, grouping or filter must not stand under the
  // new headings. Another order or page of the same report can.
  const report = response?.available && data?.params.from === period.from && data.params.to === period.to &&
    data.params.groupBy === groupBy && JSON.stringify(data.params.filter) === filterKey
    ? response
    : null;
  const loading = firstLoad || (refreshing && !report);

  const change = (update: (next: URLSearchParams) => void, keepPage = false) => {
    const next = new URLSearchParams(searchParams);
    if (!keepPage) next.delete("page");
    update(next);
    setSearchParams(next);
  };

  if (response && !response.available) {
    return <Alert type="info" showIcon message="Usage is not available" description={response.message} />;
  }

  const historyLink = (rowNames: UsageFilter): string => {
    const q = new URLSearchParams({ tab: "history" });
    writeTimeRangeParams(q, { preset: "custom", from: report?.from, to: report?.to });
    writeUsageLink(q, rowNames);
    return `/queries?${q.toString()}`;
  };

  const sortable = (key: string) => ({
    key,
    sorter: true,
    showSorterTooltip: false,
    sortDirections: ["descend" as const, "ascend" as const, "descend" as const],
    sortOrder: sort === key ? (order === "asc" ? ("ascend" as const) : ("descend" as const)) : null,
  });

  const columns: ColumnsType<UsageRow> = [
    {
      title: groupLabels[groupBy],
      ...sortable("name"),
      fixed: "left",
      width: 200,
      ellipsis: true,
      render: (_, row) => {
        const names = rowFilter(groupBy, row, filter);
        const text = usageName(groupBy, row.name, row.kind);
        if (!names) return <Text type="secondary">{text}</Text>;
        return (
          <Button type="link" size="small" style={{ padding: 0 }} title={`Show only ${text}, by ${groupBy === "role" ? "application" : "role"}`}
            onClick={() => change((next) => {
              writeUsageFilter(next, names);
              next.set("group_by", groupBy === "role" ? "application" : "role");
            })}
          >
            {text}
          </Button>
        );
      },
    },
    {
      title: `Share of ${metric.label.toLowerCase().replace("cpu", "CPU")}`,
      key: "share",
      width: 170,
      render: (_, row) => {
        const share = report ? sharePercent(row, report.total, metric.key) : null;
        return share === null ? "–" : (
          <Progress percent={share} size="small" strokeColor="var(--cc-primary)" format={() => formatPercent(share)} />
        );
      },
    },
    {
      title: "Change",
      key: "change",
      width: 90,
      align: "right",
      render: (_, row) => (report?.previousComplete
        ? (
          <Tooltip title={`${metric.label} before: ${metric.format(row.previous[metric.key])}`}>
            {row.previous[metric.key] > 0 ? formatChange(changePercent(row.current[metric.key], row.previous[metric.key])) : row.current[metric.key] > 0 ? "New" : "–"}
          </Tooltip>
        )
        : "–"),
    },
    ...usageMetrics.map((item) => ({
      title: <Tooltip title={item.hint}>{item.label}</Tooltip>,
      ...sortable(item.key),
      align: "right" as const,
      width: 115,
      render: (_: unknown, row: UsageRow) => <span style={{ whiteSpace: "nowrap" }}>{item.format(row.current[item.key])}</span>,
    })),
    {
      title: "Queries in history",
      key: "history",
      width: 140,
      render: (_, row) => {
        const names = rowFilter(groupBy, row, filter);
        return names && row.current.queries > 0 ? <Link to={historyLink(names)}>Show queries</Link> : "–";
      },
    },
  ];

  // Without any history in the period, a 0 would be wrong.
  const covered = !report || (report.archiveFrom !== null && dayjs(report.archiveFrom).isBefore(report.to));
  const activeFilters = USAGE_FILTERS.filter((name) => filter[name] !== undefined);

  return (
    <>
      <Card style={{ marginBottom: 16 }}>
        <Space wrap size={[16, 12]}>
          <Space wrap size={4}>
            {calendarRanges.map(({ key, label }) => (
              <Button key={key} size="small" onClick={() => {
                const { from, to } = calendarRange(key);
                setCustomRange(from, to);
              }}>
                {label}
              </Button>
            ))}
          </Space>
          <Space>
            <Text type="secondary">Group by</Text>
            <Segmented aria-label="Group by" value={groupBy} options={groupOptions} onChange={(value) => change((next) => next.set("group_by", value))} />
          </Space>
          <Space>
            <Text type="secondary">Measure</Text>
            <Select aria-label="Measure" value={metric.key} style={{ width: 130 }}
              options={usageMetrics.map(({ key, label }) => ({ value: key, label }))}
              onChange={(value) => change((next) => { next.set("sort", value); next.delete("order"); })}
            />
          </Space>
          <Button icon={<ReloadOutlined />} loading={refreshing} onClick={() => { refreshWindow(); setReading((value) => value + 1); }}>
            Refresh
          </Button>
          <ExportButton urlFor={(format) => usageExportUrl(params, format)} />
        </Space>
        <div style={{ marginTop: 12 }}>
          <Text strong>{formatTimeRangeWindow(period.from, period.to)}</Text>
          <Text type="secondary"> ({browserTimezone})</Text>
          {activeFilters.map((name) => (
            <Tag key={name} closable style={{ marginInlineStart: 8 }}
              onClose={(event) => { event.preventDefault(); change((next) => next.delete(name)); }}
            >
              {groupLabels[name]}: {usageName(name, filter[name] ?? "")}
            </Tag>
          ))}
        </div>
      </Card>
      <ErrorAlert error={error} />
      {report && !covered && (
        <Alert type="info" showIcon message="Nothing is known about this period"
          description={report.archiveFrom === null
            ? "The query history of this cluster is empty. Queries appear here some minutes after they end."
            : `The query history of this cluster starts at ${dayjs(report.archiveFrom).format("YYYY-MM-DD HH:mm")}, after this period.`}
        />
      )}
      {report && covered && (
        <>
          <Totals report={report} />
          <Notes report={report} />
          {report.days.length > 1 && <DayBars days={report.days} metric={metric} />}
        </>
      )}
      {!(error && !report) && covered && (
        <Card title={`Usage by ${groupLabels[groupBy].toLowerCase()}`}>
          {groupBy === "role_group" && (
            <Text type="secondary" style={{ display: "block", marginBottom: 12 }}>
              A role counts in every group that it is a member of now, directly or through another group, so the shares can add up to more than 100%.
            </Text>
          )}
          <Table<UsageRow>
            size="small"
            loading={loading || refreshing}
            dataSource={report?.rows ?? []}
            columns={columns}
            rowKey={(row) => `${row.kind ?? ""}:${row.name}`}
            scroll={{ x: 1650 }}
            locale={{ emptyText: <Empty description={loading ? "Reading the query history" : "No finished queries in this period"} /> }}
            pagination={{
              current: report?.page ?? page,
              pageSize: report?.pageSize ?? 50,
              total: report?.rowCount ?? 0,
              showSizeChanger: false,
              hideOnSinglePage: true,
            }}
            onChange={(pagination, _, sorter, extra) => {
              if (extra.action === "paginate") {
                change((next) => next.set("page", String(pagination.current ?? 1)), true);
                return;
              }
              const sorted = Array.isArray(sorter) ? sorter[0] : sorter;
              if (extra.action !== "sort" || !sorted?.columnKey) return;
              change((next) => {
                next.set("sort", String(sorted.columnKey));
                next.set("order", sorted.order === "ascend" ? "asc" : "desc");
              });
            }}
          />
        </Card>
      )}
    </>
  );
}

export default function UsagePage() {
  const canAdmin = useCan("admin");
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = canAdmin && searchParams.get("tab") === "reports" ? "reports" : "overview";
  return (
    <div>
      <Title level={3}>Usage</Title>
      {canAdmin ? (
        <Tabs
          activeKey={tab}
          destroyOnHidden
          onChange={(key) => {
            const next = new URLSearchParams(searchParams);
            if (key === "reports") next.set("tab", key);
            else next.delete("tab");
            setSearchParams(next, { replace: true });
          }}
          items={[
            { key: "overview", label: "Overview", children: <UsageOverview /> },
            { key: "reports", label: "Scheduled reports", children: <UsageReportsTab /> },
          ]}
        />
      ) : <UsageOverview />}
    </div>
  );
}
