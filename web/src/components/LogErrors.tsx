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

import { useState, type CSSProperties, type ReactNode } from "react";
import { Alert, Card, Descriptions, Space, Table, Tag, Typography } from "antd";
import { Link } from "react-router-dom";
import { getLogErrors, type LogErrorGroup, type LogErrorSample, type LogErrorsQuery, type LogErrorsResponse } from "../api/errors";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { LOG_ERRORS_PAGE_SIZE, logErrorProblems, logErrorsSourceLabel, segmentName } from "../logErrors";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

const SEVERITY_COLORS: Record<string, string> = {
  PANIC: "magenta",
  FATAL: "red",
  ERROR: "volcano",
  WARNING: "gold",
};

export function SeverityTag({ severity }: { severity: string }) {
  return <Tag color={SEVERITY_COLORS[severity]}>{severity}</Tag>;
}

/** Says when the collection is off or incomplete, so an empty list is never a surprise. */
export function LogErrorsStatus({ data }: { data: LogErrorsResponse | null }) {
  if (!data) return null;
  if (!data.enabled) {
    return (
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="Errors are not collected from the server logs"
        description="Set log_errors.enabled to true in the configuration of the agent on the coordinator and on every segment host."
      />
    );
  }
  const problems = logErrorProblems(data);
  if (problems.length === 0) return null;
  return (
    <Alert
      type="warning"
      showIcon
      style={{ marginBottom: 16 }}
      message="The list can be incomplete"
      description={
        <ul style={{ margin: 0, paddingLeft: 20, maxHeight: 200, overflowY: "auto" }}>
          {problems.map((problem) => (
            <li key={problem}>{problem}</li>
          ))}
        </ul>
      }
    />
  );
}

function Sample({ sample }: { sample: LogErrorSample }) {
  const items = [
    ["Message", sample.message],
    ["Hint", sample.hint],
    ["Detail", sample.detail],
    ["Context", sample.context],
    ["Statement", sample.statement],
    ["User", sample.user],
    ["Database", sample.database],
    ["Client", sample.remoteHost],
  ].filter(([, value]) => value);
  return (
    <Descriptions bordered size="small" column={1} styles={{ label: { width: 110 } }}>
      {items.map(([label, value]) => (
        <Descriptions.Item key={label} label={label}>
          <span className="mono" style={{ whiteSpace: "pre-wrap", wordBreak: "break-word" }}>{value}</span>
        </Descriptions.Item>
      ))}
      <Descriptions.Item label="Process">
        <span className="mono">
          pid {sample.pid}, slice {sample.sliceId}, {new Date(sample.time).toLocaleString()}
        </span>
      </Descriptions.Item>
    </Descriptions>
  );
}

// At most two lines; the full text is in the tooltip and in the expanded row.
const MESSAGE_STYLE: CSSProperties = {
  display: "-webkit-box",
  WebkitLineClamp: 2,
  WebkitBoxOrient: "vertical",
  overflow: "hidden",
  wordBreak: "break-word",
};

interface LogErrorsTableProps {
  data: LogErrorsResponse;
  query: LogErrorsQuery;
  /** Called with what changes: the sort order or the page. */
  onChange: (change: { sort?: string; page?: number; page_size?: number }) => void;
  showQuery: boolean;
  empty: ReactNode;
}

export function LogErrorsTable({ data, query, onChange, showQuery, empty }: LogErrorsTableProps) {
  const byCount = query.sort === "count";
  return (
    <Table
      size="small"
      dataSource={data.groups}
      rowKey="id"
      locale={{ emptyText: empty }}
      pagination={{
        current: query.page ?? 1,
        pageSize: query.page_size ?? LOG_ERRORS_PAGE_SIZE,
        total: data.totalGroups,
        showSizeChanger: showQuery,
        hideOnSinglePage: !showQuery,
        showTotal: (total) => `${total} groups`,
      }}
      onChange={(pagination, _filters, sorter, { action }) => {
        if (action === "paginate") onChange({ page: pagination.current, page_size: pagination.pageSize });
        if (action === "sort" && !Array.isArray(sorter)) {
          onChange({ sort: sorter.order && sorter.columnKey === "count" ? "count" : undefined, page: 1 });
        }
      }}
      scroll={{ x: 900 }}
      expandable={{
        expandedRowRender: (group) => (
          <Space direction="vertical" style={{ width: "100%" }}>
            {group.samples.map((sample) => (
              <Sample key={`${sample.time}-${sample.message}`} sample={sample} />
            ))}
          </Space>
        ),
      }}
      columns={[
        {
          title: "Last seen",
          dataIndex: "lastTime",
          key: "time",
          width: 175,
          sorter: true,
          sortDirections: ["descend"],
          sortOrder: byCount ? null : "descend",
          render: (value: string) => <span className="mono">{new Date(value).toLocaleString()}</span>,
        },
        {
          title: "Severity",
          dataIndex: "severity",
          width: 95,
          render: (value: string) => <SeverityTag severity={value} />,
        },
        {
          title: "Message",
          key: "message",
          render: (_: unknown, group: LogErrorGroup) => {
            const text = group.samples[0]?.message;
            return (
              <div title={text} style={MESSAGE_STYLE}>
                <Text type="secondary" className="mono">
                  {group.sqlstate}
                </Text>{" "}
                {text}
              </div>
            );
          },
        },
        {
          title: "Host and segment",
          key: "where",
          width: 200,
          ellipsis: true,
          render: (_: unknown, group: LogErrorGroup) => `${group.host}, ${segmentName(group.segindex)}`,
        },
        ...(showQuery
          ? [
              {
                title: "Query",
                key: "query",
                width: 120,
                render: (_: unknown, group: LogErrorGroup) =>
                  group.ssid > 0 ? (
                    <Link className="mono" to={`/query/${group.ssid}/${group.ccnt}`}>
                      {group.ssid}/{group.ccnt}
                    </Link>
                  ) : (
                    <Text type="secondary">server event</Text>
                  ),
              },
            ]
          : []),
        {
          title: "Records",
          dataIndex: "count",
          key: "count",
          width: 100,
          align: "right",
          sorter: true,
          sortDirections: ["descend"],
          sortOrder: byCount ? "descend" : null,
        },
      ]}
    />
  );
}

// The clocks of the hosts can differ a little.
const CLOCK_SLACK_MS = 60_000;

function shiftTime(value: string | null | undefined, ms: number): string | undefined {
  const time = value ? Date.parse(value) : NaN;
  // An unset protobuf time is 1970.
  return time > 0 ? new Date(time + ms).toISOString() : undefined;
}

/** The errors that one query raised on the coordinator and on all segments. */
export function QueryLogErrorsCard({
  ssid,
  ccnt,
  start,
  end,
}: {
  ssid: number;
  ccnt: number;
  start?: string | null;
  end?: string | null;
}) {
  // Session numbers start again with the database, so leave out other queries
  // with the same key.
  const from = shiftTime(start, -CLOCK_SLACK_MS);
  const to = shiftTime(end, CLOCK_SLACK_MS);
  const [view, setView] = useState<LogErrorsQuery>({});
  const { data, loading, error, refresh } = useApi(
    (signal) => getLogErrors({ ...view, ssid, ccnt, from, to }, { signal }),
    [view, ssid, ccnt, from, to],
  );
  useLiveRefresh(refresh);
  return (
    <Card
      size="small"
      title="Errors in the server logs"
      loading={loading}
      style={{ marginBottom: 16 }}
      extra={data?.enabled && <Text type="secondary">{logErrorsSourceLabel(data.source)}</Text>}
    >
      <ErrorAlert error={error} />
      {data && !data.enabled && (
        <Text type="secondary">Not collected. An administrator can turn on log_errors in the agent configuration.</Text>
      )}
      {data?.enabled && (
        <>
          <LogErrorsStatus data={data} />
          {data.totalGroups > 0 ? (
            <LogErrorsTable
              data={data}
              query={view}
              onChange={(change) => setView((old) => ({ ...old, ...change }))}
              showQuery={false}
              empty={null}
            />
          ) : (
            <Text type="secondary">
              {to ? "No errors or warnings for this query." : "No errors or warnings for this query so far."}
            </Text>
          )}
        </>
      )}
    </Card>
  );
}
