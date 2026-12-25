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


import { Alert, Card, Progress, Space, Table, Tag, Tooltip, Typography } from "antd";
import { useApi } from "../hooks/useApi";
import { getQueryNodeProgress, type PlanNodeProgress } from "../api/client";
import { nodeDepths, nodePercent, nodeSkew } from "../planProgress";
import ErrorAlert from "./ErrorAlert";

const { Paragraph, Text } = Typography;

const NODE_STATUS: Record<PlanNodeProgress["status"], { label: string; color?: string; help: string }> = {
  unknown: { label: "No data", help: "No process has reported this node. It may not have started, or it finished before the first sample." },
  noOutput: { label: "No rows yet", help: "The node has not returned a row. It may already be reading its input, for example to sort it." },
  running: { label: "Running", color: "blue", help: "The node returns rows." },
  finished: { label: "Finished", color: "green", help: "The node has returned all its rows." },
  ended: { label: "Ended", help: "Some or all processes of this node no longer report. The rows are the last values seen, not the final ones." },
};

function formatRows(value: number): string {
  return Math.round(value).toLocaleString();
}

function NodeStatusTag({ node }: { node: PlanNodeProgress }) {
  const status = NODE_STATUS[node.status];
  const seen = node.status === "ended" && node.lastSeen ? ` Last seen ${new Date(node.lastSeen).toLocaleTimeString()}.` : "";
  return (
    <Space size={4}>
      <Tooltip title={status.help + seen}><Tag color={status.color}>{status.label}</Tag></Tooltip>
      {node.spilled && <Tooltip title="The node wrote temporary files to disk."><Tag color="orange">Spill</Tag></Tooltip>}
    </Space>
  );
}

function LargestSegment({ node }: { node: PlanNodeProgress }) {
  const skew = nodeSkew(node);
  if (skew === null) return "—";
  return (
    <Tooltip title={`${formatRows(node.maxRows)} rows, ${skew.toFixed(1)} times the average`}>
      <Text type={skew >= 2 ? "warning" : undefined}>seg {node.maxSegment} ({skew.toFixed(1)}×)</Text>
    </Tooltip>
  );
}

/** Rows that each plan node has processed so far. */
export default function PlanProgressPanel({ ssid, ccnt, completed }: { ssid: number; ccnt: number; completed: boolean }) {
  const { data, error } = useApi(
    (signal) => getQueryNodeProgress(ssid, ccnt, { signal }),
    [ssid, ccnt, completed],
    (current) => (completed || (current && !["running", "noData"].includes(current.status)) ? 0 : 3000),
  );
  const nodes = data?.nodes ?? [];
  if ((!data && !error) || (completed && nodes.length === 0)) return null;

  // The last answer may be older than the end of the query.
  const ended = completed || data?.status === "ended";
  const depths = nodeDepths(nodes);
  return (
    <Card title="Plan node progress" style={{ marginBottom: 16 }}>
      <ErrorAlert error={error} />
      {data?.status === "disabled" && (
        <Text type="secondary">
          Switched off. An administrator can turn it on with plan_node_progress_enabled in the coordinator configuration.
        </Text>
      )}
      {data?.status === "unsupported" && (
        <Alert
          type="info"
          showIcon
          message="The database cannot report plan node progress"
          description="It needs the extension gp_stats_collector 1.2 or newer in the database that Command Center connects to, and pg_query_state.enable set to on."
        />
      )}
      {data?.status === "noData" && (
        <Alert
          type="info"
          showIcon
          message="The database reports no progress for this query yet"
          description="The query may wait for a lock or run a subquery first. CREATE TABLE AS and materialized views never report progress."
        />
      )}
      {ended && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: nodes.length > 0 ? 12 : 0 }}
          message={nodes.length > 0 ? "These are the last values seen, not the final ones" : "No progress was collected for this query"}
          description="The query has ended, or its session now runs another statement, for example inside a function."
        />
      )}
      {data && data.failedHosts > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message={`${data.failedHosts} segment host(s) did not answer; the values are not complete`}
        />
      )}
      {nodes.length > 0 && (
        <>
          <Paragraph type="secondary">
            Rows are added up over all segments{data?.sampledAt ? `, as of ${new Date(data.sampledAt).toLocaleTimeString()}` : ""}.
            The percentage compares them with the planner estimate, which can be wrong. Cloudberry does not report the time spent in each node.
          </Paragraph>
          <Table
            dataSource={nodes}
            rowKey="id"
            size="small"
            pagination={false}
            scroll={{ x: 1000 }}
            columns={[
              {
                title: "Node",
                key: "node",
                render: (_: unknown, node: PlanNodeProgress) => (
                  <div style={{ paddingLeft: (depths.get(node.id) ?? 0) * 12, whiteSpace: "nowrap" }}>
                    {node.name || `Plan node ${node.id}`}{node.relation && <Text type="secondary"> on {node.relation}</Text>}
                  </div>
                ),
              },
              { title: "Slice", dataIndex: "sliceId", width: 60 },
              { title: "Status", key: "status", width: 160, render: (_: unknown, node: PlanNodeProgress) => <NodeStatusTag node={node} /> },
              {
                title: "Rows",
                key: "rows",
                align: "right" as const,
                width: 130,
                render: (_: unknown, node: PlanNodeProgress) => (node.processes > 0 ? `${node.status === "ended" ? "≥ " : ""}${formatRows(node.rows)}` : "—"),
              },
              {
                title: "Estimated rows",
                key: "estimate",
                align: "right" as const,
                width: 130,
                render: (_: unknown, node: PlanNodeProgress) =>
                  node.estimatedRows > 0 ? `${formatRows(node.estimatedRows)}${node.loops > 1 ? ` × ${formatRows(node.loops)} loops` : ""}` : "—",
              },
              {
                title: "Progress",
                key: "progress",
                width: 150,
                render: (_: unknown, node: PlanNodeProgress) => {
                  const percent = nodePercent(node);
                  return percent === null ? "—" : <Progress percent={percent} size="small" />;
                },
              },
              {
                title: "Rows/s",
                key: "rate",
                align: "right" as const,
                width: 110,
                render: (_: unknown, node: PlanNodeProgress) => (!ended && node.status === "running" && node.rowsPerSecond > 0 ? formatRows(node.rowsPerSecond) : "—"),
              },
              { title: "Largest segment", key: "largest", width: 120, render: (_: unknown, node: PlanNodeProgress) => <LargestSegment node={node} /> },
              {
                title: "Processes",
                key: "processes",
                width: 90,
                render: (_: unknown, node: PlanNodeProgress) =>
                  node.expectedProcesses > 0 ? `${node.processes} of ${node.expectedProcesses}` : node.processes,
              },
            ]}
          />
        </>
      )}
    </Card>
  );
}
