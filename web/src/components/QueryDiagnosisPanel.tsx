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

import { Link } from "react-router-dom";
import { Alert, Card, Space, Spin, Table, Tag, Typography } from "antd";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { getQueryRuntimeReplay } from "../api/client";
import { diagnoseQuery, type DiagnosisFinding, type DiagnosisReport, type QueryDiagnosisSource } from "../diagnosis";
import { isNotFound } from "../api/http";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

function severityColor(severity: DiagnosisFinding["severity"]): string {
  if (severity === "critical") return "red";
  if (severity === "warning") return "orange";
  return "blue";
}

/** The findings of a report, the same for a query and for a pasted plan. */
export function DiagnosisFindings({ report }: { report: DiagnosisReport }) {
  const canViewAll = useCan("viewAll"); // the links lead to cluster pages
  return (
    <>
      {report.findings.length === 0 ? (
        <Alert
          type="success"
          showIcon
          style={{ marginTop: 12, marginBottom: 12 }}
          message="No obvious issue found by the current rules"
          description="This does not prove the query is optimal; see the rules not evaluated below."
        />
      ) : (
        report.findings.map((finding) => (
          <Card key={finding.id} size="small" style={{ marginTop: 12 }}>
            <Space wrap align="center" size={[8, 8]}>
              <Tag color={severityColor(finding.severity)}>{finding.severity.toUpperCase()}</Tag>
              <Text strong>{finding.title}</Text>
            </Space>
            <div style={{ marginTop: 8 }}>{finding.summary}</div>
            {finding.evidence.length > 0 && (
              <ul className="query-diagnosis-evidence">
                {finding.evidence.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            )}
            <Text>
              <Text strong>Suggestion: </Text>
              {finding.suggestion}
            </Text>
            {canViewAll && finding.links.length > 0 && (
              <div style={{ marginTop: 8 }}>
                <Space wrap size={[12, 4]}>
                  {finding.links.map((link) => (
                    <Link key={`${finding.id}-${link.to}`} to={link.to}>
                      {link.label}
                    </Link>
                  ))}
                </Space>
              </div>
            )}
          </Card>
        ))
      )}

      {report.hotspots.length > 0 && (
        <Card
          size="small"
          title="Replay CPU hotspots"
          style={{ marginTop: 12 }}
          extra={
            report.frameTime
              ? <Text type="secondary">Latest frame: {new Date(report.frameTime).toLocaleString()}</Text>
              : undefined
          }
        >
          <Table
            size="small"
            pagination={false}
            dataSource={report.hotspots}
            rowKey="sliceId"
            columns={[
              {
                title: "Slice",
                key: "slice",
                render: (_: unknown, row: { sliceId: number; label: string }) =>
                  `slice ${row.sliceId} · ${row.label}`,
              },
              { title: "CPU ticks", dataIndex: "cpuTicks", key: "cpuTicks", width: 120 },
              {
                title: "Share",
                dataIndex: "sharePercent",
                key: "sharePercent",
                width: 110,
                render: (value: number) => `${value.toFixed(1)}%`,
              },
            ]}
          />
          {(report.observedSegments.length > 0 || report.expectedSegments !== null) && (
            <Text type="secondary" style={{ display: "block", marginTop: 8 }}>
              Observed worker segments: {report.observedSegments.length}
              {report.expectedSegments !== null ? ` / ${report.expectedSegments} expected` : ""}
              {report.observedSegments.length > 0 ? ` (${report.observedSegments.join(", ")})` : ""}
            </Text>
          )}
        </Card>
      )}

      {report.notEvaluated.length > 0 && (
        <Text type="secondary" style={{ display: "block", marginTop: 12, fontSize: 12 }}>
          Not evaluated: {report.notEvaluated.join(" ")}
        </Text>
      )}
    </>
  );
}

export function findingsSummary(report: DiagnosisReport): string {
  const issues = report.findings.length;
  const warnings = report.findings.filter((finding) => finding.severity !== "info").length;
  if (issues === 0) return "No findings from current rules";
  return `${issues} finding${issues === 1 ? "" : "s"}${warnings > 0 ? ` · ${warnings} need attention` : ""}`;
}

export default function QueryDiagnosisPanel({
  source,
  ssid,
  ccnt,
  completed = false,
}: {
  source: QueryDiagnosisSource;
  ssid: number;
  ccnt: number;
  completed?: boolean;
}) {
  const { data: loaded, loading, error } = useApi(
    () => getQueryRuntimeReplay(ssid, ccnt),
    [ssid, ccnt],
    completed ? 0 : 5000,
  );
  // 404: an ended session, for a user who sees only their own work. The hook
  // keeps the last data, which must not stay in the diagnosis.
  const notFound = isNotFound(error);
  const replay = notFound ? null : loaded;
  const report = diagnoseQuery(source, replay);
  const noReplay = notFound || (!loading && !error && replay && !replay.available);

  return (
    <Card
      title="Automatic diagnosis"
      style={{ marginBottom: 16 }}
      extra={
        <Text type="secondary">{findingsSummary(report)}</Text>
      }
    >
      <ErrorAlert error={notFound ? null : error} />
      <Spin spinning={loading && !replay}>
        <Text type="secondary">
          Rules use the plan text, query counters and the retained procfs replay. Suggestions are read-only.
        </Text>

        {noReplay && (
          <Alert
            type="info"
            showIcon
            style={{ marginTop: 12, marginBottom: 12 }}
            message="Replay snapshots are not retained for this query"
            description="Spill, wait and plan rules still run; skew and hotspot rules need a recent procfs replay window."
          />
        )}

        <DiagnosisFindings report={report} />
      </Spin>
    </Card>
  );
}
