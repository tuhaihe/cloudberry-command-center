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

import { useState } from "react";
import { Alert, Button, Card, DatePicker, Empty, Space, Table, Tag, Tooltip, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import { Link, useSearchParams } from "react-router-dom";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { getFailoverHistory, type FailoverEvent, type FailoverHistoryResponse } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { RangePicker } = DatePicker;
const { Text } = Typography;

const eventLabels: Record<string, { label: string; color?: string }> = {
  promoted: { label: "Promoted to primary", color: "orange" },
  demoted: { label: "Demoted to mirror", color: "orange" },
  down: { label: "Went down", color: "red" },
  up: { label: "Came back up", color: "green" },
  in_sync: { label: "Back in sync", color: "green" },
  out_of_sync: { label: "Out of sync", color: "orange" },
  state_reported: { label: "State reported" },
};

function WhatHappened({ event }: { event: FailoverEvent }) {
  if (!event.event || !event.state) return <>{event.description || "—"}</>;
  const { label, color } = eventLabels[event.event] ?? { label: event.event };
  const { role, status, mode } = event.state;
  return (
    <Tooltip title={event.description}>
      <Tag color={color}>{label}</Tag>
      <Text type={status === "d" ? "danger" : "secondary"}>
        {role === "p" ? "Primary" : "Mirror"}, {status === "u" ? "up" : "down"},{" "}
        {mode === "s" ? "in sync" : "not in sync"}
      </Text>
    </Tooltip>
  );
}

const columns = [
  {
    title: "Time",
    dataIndex: "time",
    width: 160,
    render: (value: string) => dayjs(value).format("YYYY-MM-DD HH:mm:ss"),
  },
  {
    title: "Content",
    dataIndex: "content",
    width: 90,
    render: (value: number | null) => (value === null ? "—" : value < 0 ? "Coordinator" : value),
  },
  { title: "DBID", dataIndex: "dbid", width: 60 },
  {
    title: "Current host",
    dataIndex: "hostname",
    width: 150,
    render: (value: string, event: FailoverEvent) => (value ? `${value}:${event.port}` : "—"),
  },
  {
    title: "What happened",
    key: "event",
    render: (_: unknown, event: FailoverEvent) => <WhatHappened event={event} />,
  },
];

function count(segments: number, singular: string, plural: string): string {
  return `${segments} ${segments === 1 ? singular : plural}`;
}

/** Says whether the last failover still needs work, and where to do it. */
function CurrentState({ current }: { current: FailoverHistoryResponse["current"] }) {
  const { down, notPreferredRole } = current;
  if (down > 0) {
    return (
      <Alert
        type="error"
        showIcon
        message={`${count(down, "segment is", "segments are")} down now`}
        description={
          <>
            Find the cause on the host, then <Link to="/cluster?tab=recovery">recover the segments</Link>.
          </>
        }
      />
    );
  }
  if (notPreferredRole > 0) {
    return (
      <Alert
        type="warning"
        showIcon
        message={`${count(notPreferredRole, "segment is", "segments are")} not in the preferred role`}
        description={
          <>
            All segments are up, but the load may be uneven. When they are in sync,{" "}
            <Link to="/cluster?tab=recovery">rebalance the cluster</Link>. It cancels running queries.
          </>
        }
      />
    );
  }
  return (
    <>
      <Tag color="green">OK</Tag>All segments are up and in their preferred role.
    </>
  );
}

function validTime(value: string | null): string | undefined {
  return value && dayjs(value).isValid() ? dayjs(value).toISOString() : undefined;
}

export default function FailoverHistoryTab({ active }: { active: boolean }) {
  // "from" and "to" in the URL belong to the global time range.
  const [searchParams, setSearchParams] = useSearchParams();
  const from = validTime(searchParams.get("history_from"));
  const to = validTime(searchParams.get("history_to"));
  const [paging, setPaging] = useState({ page: 1, pageSize: 20 });
  const { data, loading, refreshing, error, refresh } = useApi(
    async (signal) => {
      const history = await getFailoverHistory(
        { from, to, ...paging },
        { signal },
      );
      return { ...history, from, to, paging };
    },
    [from, to, paging],
  );
  // useApi keeps the old data while a new request runs or after it failed. Do
  // not show those rows under another time range or page.
  const current = data && data.from === from && data.to === to && data.paging === paging ? data : null;
  // A refresh cancels the running request, so a slow one would never finish.
  // The tab stays mounted while another one is shown.
  useLiveRefresh(() => {
    if (active && !loading && !refreshing) refresh();
  });

  const setRange = (nextFrom?: string, nextTo?: string) => {
    const next = new URLSearchParams(searchParams);
    next.delete("history_from");
    next.delete("history_to");
    if (nextFrom) next.set("history_from", nextFrom);
    if (nextTo) next.set("history_to", nextTo);
    setSearchParams(next, { replace: true });
    setPaging((previous) => ({ ...previous, page: 1 }));
  };

  return (
    <>
      <ErrorAlert error={error} />
      {data && !error && <CurrentState current={data.current} />}
      <Card style={{ marginTop: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <Space wrap>
            <RangePicker
              showTime
              allowEmpty={[true, true]}
              value={[from ? dayjs(from) : null, to ? dayjs(to) : null]}
              onChange={(values) => setRange(values?.[0]?.toISOString(), values?.[1]?.toISOString())}
            />
            <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
              Refresh
            </Button>
          </Space>
          <Text type="secondary">
            Segment changes recorded in gp_configuration_history. It stores only the DBID, so the
            host is where the segment runs now.
          </Text>
          <Table
            columns={columns}
            dataSource={current?.events ?? []}
            loading={!current && !error}
            locale={{
              emptyText: (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  description={
                    !current
                      ? "The history could not be loaded"
                      : from || to
                        ? "No segment changes in this time range. Clear the range to see all."
                        : "No segment changes recorded. A cluster without mirrors cannot fail over."
                  }
                />
              ),
            }}
            rowKey={(event) => `${event.time}-${event.dbid}-${event.description}`}
            pagination={{
              current: paging.page,
              pageSize: paging.pageSize,
              total: data?.total ?? 0,
              showSizeChanger: true,
              showTotal: (total) => `${total} events`,
              onChange: (page, pageSize) => setPaging({ page, pageSize }),
            }}
            scroll={{ x: 800 }}
            size="small"
          />
        </Space>
      </Card>
    </>
  );
}
