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

import { useMemo, useState } from "react";
import { Alert, Button, Card, Col, Drawer, Empty, Row, Select, Space, Spin, Statistic, Table, Tabs, Tag, Tooltip, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { getBackupHistory, type BackupRecord, type Operation } from "../api/client";
import { describeScope, restoreBlocker } from "../backups";
import BackupDetailDrawer from "../components/BackupDetailDrawer";
import { BackupNowModal, RestoreModal } from "../components/BackupModals";
import ErrorAlert from "../components/ErrorAlert";
import OperationHistory from "../components/OperationHistory";
import OperationPanel from "../components/OperationPanel";
import { formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { useOperations } from "../hooks/useOperations";
import { useUrlParams } from "../hooks/useUrlParams";
import { browserTimezone } from "../usage";
import BackupSchedulesTab from "./BackupSchedulesTab";

const { Title, Text } = Typography;

const kinds = ["backup", "restore", "backup-cleanup"];

function formatTime(value?: string | null): string {
  if (!value) return "–";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function formatTimestamp(value: string): string {
  return value.length === 14
    ? `${value.slice(0, 4)}-${value.slice(4, 6)}-${value.slice(6, 8)} ${value.slice(8, 10)}:${value.slice(10, 12)}:${value.slice(12, 14)}`
    : value;
}

function statusColor(status: string): string {
  const normalized = status.toLowerCase();
  if (normalized === "success") return "green";
  if (normalized === "failure") return "red";
  if (normalized === "in progress") return "blue";
  return "default";
}

function typeColor(type: string): string {
  if (type === "incremental") return "purple";
  if (type === "data-only") return "cyan";
  if (type === "metadata-only") return "gold";
  return "blue";
}

function StatusTag({ backup }: { backup: BackupRecord }) {
  return (
    <Space size={[0, 4]} wrap>
      <Tag color={statusColor(backup.status)}>{backup.status || "Unknown"}</Tag>
      {backup.deleted && <Tag>Deleted</Tag>}
      {!backup.deleted && backup.dateDeleted && <Tooltip title={backup.dateDeleted}><Tag color="red">Not fully deleted</Tag></Tooltip>}
    </Space>
  );
}

export default function BackupsPage() {
  const canAdmin = useCan("admin");
  const [params, setParams] = useUrlParams();
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getBackupHistory({ signal }), []);
  const operations = useOperations(kinds);
  const [backingUp, setBackingUp] = useState(false);
  const [restoring, setRestoring] = useState<BackupRecord | null>(null);
  // The one that was started here stays open after its end.
  const [started, setStarted] = useState("");

  const databaseFilter = params.get("database") ?? undefined;
  const statusFilter = params.get("status") ?? undefined;
  const typeFilter = params.get("type") ?? undefined;
  const backups = useMemo(() => data?.backups ?? [], [data]);
  const values = (pick: (backup: BackupRecord) => string) =>
    Array.from(new Set(backups.map(pick).filter(Boolean))).sort().map((value) => ({ value, label: value }));
  const filtered = backups.filter((backup) =>
    (!statusFilter || backup.status === statusFilter) && (!databaseFilter || backup.database === databaseFilter) &&
    (!typeFilter || backup.backupType === typeFilter));
  const lastGood = backups.find((backup) => backup.status.toLowerCase() === "success" && !backup.deleted);
  const missingTools = data?.tools?.missing ?? [];

  const openBackup = (timestamp: string) => setParams({ backup: timestamp, operation: "" });
  const openOperation = (id: string) => setParams({ operation: id, backup: "" });
  const onStarted = (operation: Operation) => {
    setBackingUp(false);
    setRestoring(null);
    setStarted(operation.id);
    operations.refresh();
  };
  const current = operations.active?.id ?? started;
  const opened = params.get("backup") ?? "";
  const openedOperation = params.get("operation") ?? "";

  const history = (
    <Spin spinning={loading}>
      {data && !data.available && (
        <Empty description={data.message || "No backup history is available"}>
          {data.historyFile && <Text type="secondary">Expected history database: <span className="mono">{data.historyFile}</span></Text>}
        </Empty>
      )}
      {data?.available && (
        <Space direction="vertical" size={12} style={{ width: "100%" }}>
          <Space wrap>
            <Select allowClear aria-label="Database" placeholder="Any database" value={databaseFilter} options={values((backup) => backup.database)}
              onChange={(value) => setParams({ database: value ?? "" })} style={{ width: 190 }} />
            <Select allowClear aria-label="Status" placeholder="Any status" value={statusFilter} options={values((backup) => backup.status)}
              onChange={(value) => setParams({ status: value ?? "" })} style={{ width: 150 }} />
            <Select allowClear aria-label="Type" placeholder="Any type" value={typeFilter} options={values((backup) => backup.backupType)}
              onChange={(value) => setParams({ type: value ?? "" })} style={{ width: 150 }} />
            <Text type="secondary">Showing {filtered.length} of {backups.length} backups. Times are in {browserTimezone}.</Text>
          </Space>
          <Table<BackupRecord>
            size="small"
            dataSource={filtered}
            rowKey="timestamp"
            scroll={{ x: 1250 }}
            pagination={{ defaultPageSize: 20, showSizeChanger: true }}
            columns={[
              {
                title: "Backup", dataIndex: "timestamp", width: 160,
                render: (timestamp: string) => <Button type="link" size="small" className="mono" style={{ padding: 0 }} onClick={() => openBackup(timestamp)}>{timestamp}</Button>,
              },
              { title: "Started", dataIndex: "backupTime", width: 190, render: (value: string | null, row) => (value ? formatTime(value) : formatTimestamp(row.timestamp)) },
              { title: "Status", key: "status", width: 160, render: (_, row) => <StatusTag backup={row} /> },
              { title: "Database", dataIndex: "database", width: 150 },
              { title: "Type", dataIndex: "backupType", width: 130, render: (value: string) => <Tag color={typeColor(value)}>{value}</Tag> },
              { title: "Contents", key: "contents", width: 170, render: (_, row) => describeScope(row) },
              { title: "Duration", key: "duration", width: 100, render: (_, row) => (row.endTime ? formatDuration(row.durationSeconds) : "–") },
              { title: "Stored", key: "stored", width: 220, ellipsis: true, render: (_, row) => row.plugin || row.backupDir || "Data directories" },
              ...(canAdmin ? [{
                title: "", key: "actions", width: 100,
                render: (_: unknown, row: BackupRecord) => (
                  <Tooltip title={restoreBlocker(row)}>
                    <Button type="link" size="small" disabled={restoreBlocker(row) !== ""} onClick={() => setRestoring(row)}>Restore…</Button>
                  </Tooltip>
                ),
              }] : []),
            ]}
          />
          {data.historyFile && <Text type="secondary">Source: <span className="mono">{data.historyFile}</span></Text>}
        </Space>
      )}
    </Spin>
  );

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Space align="center" wrap>
        <Title level={3} style={{ margin: 0 }}>Backups</Title>
        <Button icon={<ReloadOutlined />} onClick={() => { refresh(); operations.refresh(); }} loading={loading || refreshing}>Refresh</Button>
        {canAdmin && <Button type="primary" onClick={() => setBackingUp(true)}>Back up now…</Button>}
        {data && <Text type="secondary">Read at {formatTime(data.generatedAt)}</Text>}
      </Space>
      <ErrorAlert error={error ?? operations.error} />
      {missingTools.length > 0 && (
        <Alert type="warning" showIcon message={`Not installed: ${missingTools.join(", ")}`}
          description={<>{data?.tools?.hint} They are expected in <span className="mono">{data?.tools?.directory}</span> on the coordinator.</>} />
      )}
      {data?.available && (
        <Row gutter={[16, 16]}>
          {[
            { title: "Backups", value: data.summary.total },
            { title: "Successful", value: data.summary.successful },
            { title: "Failed", value: data.summary.failed },
            { title: "In progress", value: data.summary.inProgress },
            { title: "Last successful backup", value: formatTime(data.summary.lastSuccessAt) },
          ].map(({ title, value }) => <Col key={title} flex={title.startsWith("Last") ? "2 1 240px" : "1 1 130px"}><Card size="small"><Statistic title={title} value={value} /></Card></Col>)}
        </Row>
      )}
      {current && (
        <Card size="small" title="Current operation" extra={!operations.active && <Button type="link" size="small" onClick={() => setStarted("")}>Close</Button>}>
          <OperationPanel key={current} id={current} onFinished={() => { setStarted(current); refresh(); operations.refresh(); }} />
        </Card>
      )}
      <Card size="small">
        <Tabs
          activeKey={params.get("tab") ?? "history"}
          onChange={(tab) => setParams({ tab: tab === "history" ? "" : tab })}
          items={[
            { key: "history", label: "Backup history", children: history },
            {
              key: "schedules", label: "Schedules", children: (
                <BackupSchedulesTab status={operations.status} last={lastGood} onStarted={onStarted} onOpenBackup={openBackup} onOpenOperation={openOperation} />
              ),
            },
            { key: "operations", label: "Operations", children: <OperationHistory operations={operations.operations} loading={operations.loading} /> },
          ]}
        />
      </Card>
      {opened && (
        <BackupDetailDrawer timestamp={opened} statusTag={(backup) => <StatusTag backup={backup} />} onOpen={openBackup} onOpenOperation={openOperation}
          onRestore={(backup) => { setParams({ backup: "" }); setRestoring(backup); }} onClose={() => setParams({ backup: "" })} />
      )}
      {openedOperation && (
        <Drawer open width="min(900px, 95vw)" title="Operation" onClose={() => setParams({ operation: "" })}><OperationPanel id={openedOperation} /></Drawer>
      )}
      {backingUp && <BackupNowModal status={operations.status} last={lastGood} onStarted={onStarted} onClose={() => setBackingUp(false)} />}
      {restoring && <RestoreModal backup={restoring} status={operations.status} onStarted={onStarted} onClose={() => setRestoring(null)} />}
    </Space>
  );
}
