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

import { Alert, Card, Descriptions, Empty, Spin } from "antd";
import { getTableHistory, type SizePoint, type TableUse } from "../api/client";
import { useApi } from "../hooks/useApi";
import { tableUseLabel } from "../tableInsights";
import ErrorAlert from "./ErrorAlert";
import { MetricLineChart } from "./MetricTrendCharts";

const DAYS = 90;
const DAY_MS = 86_400_000;

function usedAt(at: string | null, user: string | undefined, use: TableUse): string {
  if (!at) return "None seen";
  const time = new Date(at).toLocaleString();
  if (use.source === "counters") return `Before ${time}`;
  return user ? `${time} by ${user}` : time;
}

function series(name: string, points: SizePoint[], size: (point: SizePoint) => number) {
  return { name, values: points.map(size), peaks: points.map(() => null) };
}

/** When one table was used and how it grew. */
export default function TableUsagePanel(props: { database: string; schema: string; table: string }) {
  const { database, schema, table } = props;
  const { data, loading, error } = useApi(
    (signal) => getTableHistory({ database, schema, table, days: DAYS }, { signal }),
    [database, schema, table],
  );
  const use = data?.use;
  const now = Date.now();
  return (
    <Spin spinning={loading}>
      <ErrorAlert error={error} />
      <Card title="Activity" size="small" style={{ marginBottom: 16 }}>
        {use ? (
          <Descriptions bordered size="small" column={{ xs: 1, sm: 1, md: 2, lg: 2, xl: 2, xxl: 2 }}>
            <Descriptions.Item label={`Use in the last ${DAYS} days`}>{tableUseLabel(use)}</Descriptions.Item>
            <Descriptions.Item label="Observed since">{new Date(use.observedSince).toLocaleString()}</Descriptions.Item>
            <Descriptions.Item label="Last read">{usedAt(use.lastRead, use.lastReader, use)}</Descriptions.Item>
            <Descriptions.Item label="Last write">{usedAt(use.lastWrite, use.lastWriter, use)}</Descriptions.Item>
            <Descriptions.Item label="Statements that read">{use.reads?.toLocaleString() ?? "—"}</Descriptions.Item>
            <Descriptions.Item label="Statements that wrote">{use.writes?.toLocaleString() ?? "—"}</Descriptions.Item>
            <Descriptions.Item label="Files changed">
              {use.filesChangedAt ? new Date(use.filesChangedAt).toLocaleString() : "—"}
            </Descriptions.Item>
            <Descriptions.Item label="Source">
              {use.source === "counters" ? "Counters of the segments, compared between scans" : "gp_relaccess_stats"}
            </Descriptions.Item>
          </Descriptions>
        ) : (
          !loading && !error && (
            <Empty description="The last scan does not list this table. It lists the largest tables, and partitions only as part of their table." />
          )
        )}
      </Card>
      {data && !data.history.available ? (
        <Alert type="info" showIcon message="The size over time is not available" description={data.history.reason} />
      ) : (
        data && (
          <MetricLineChart
            chart={{
              title: `Size in the last ${DAYS} days`,
              mode: "bytes",
              series: [
                series("table", data.points, (point) => point.tableBytes),
                series("indexes", data.points, (point) => point.indexBytes),
              ],
            }}
            times={data.points.map((point) => Date.parse(point.time))}
            axis={{ from: now - DAYS * DAY_MS, to: now }}
            gapMs={2.5 * DAY_MS}
          />
        )
      )}
    </Spin>
  );
}
