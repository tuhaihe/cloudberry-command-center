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

import { useState, type ReactNode } from "react";
import { Alert, Button, Collapse, Descriptions, Drawer, Empty, Input, Space, Spin, Tag, Tooltip, Typography } from "antd";
import { getBackup, getBackupOutput, type BackupDetail, type BackupRecord } from "../api/client";
import { describeScope, restoreBlocker } from "../backups";
import { formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

function Names({ names }: { names?: string[] }) {
  if (!names?.length) return <>–</>;
  return <span className="mono" style={{ overflowWrap: "anywhere" }}>{names.join(", ")}</span>;
}

function Links({ timestamps, onOpen }: { timestamps?: string[]; onOpen: (timestamp: string) => void }) {
  if (!timestamps?.length) return <>None</>;
  return (
    <Space wrap size={8}>
      {timestamps.map((timestamp) => (
        <Button key={timestamp} type="link" size="small" style={{ padding: 0 }} className="mono" onClick={() => onOpen(timestamp)}>{timestamp}</Button>
      ))}
    </Space>
  );
}

function FileCheck({ detail }: { detail: BackupDetail }) {
  if (detail.problems.length > 0) {
    return (
      <Alert type="error" showIcon message="Files of this backup are missing"
        description={<ul style={{ margin: 0, paddingInlineStart: 20 }}>{detail.problems.map((line) => <li key={line} style={{ overflowWrap: "anywhere" }}>{line}</li>)}</ul>} />
    );
  }
  if (detail.unchecked) return <Alert type="info" showIcon message="The files were not checked" description={detail.unchecked} />;
  return <Alert type="success" showIcon message="All files are there, on the coordinator and on every segment" />;
}

function OutputBlock({ text, label }: { text: string; label: string }) {
  if (!text) return <Text type="secondary">It was not found on the coordinator.</Text>;
  return (
    <pre className="mono" tabIndex={0} aria-label={label} style={{
      margin: 0, padding: 12, maxHeight: 360, overflow: "auto", whiteSpace: "pre-wrap", overflowWrap: "anywhere",
      background: "var(--cc-bg-code)", border: "1px solid var(--cc-border)", borderRadius: 6, fontSize: 12,
    }}>{text}</pre>
  );
}

function Output({ timestamp }: { timestamp: string }) {
  const { data, loading, error } = useApi((signal) => getBackupOutput(timestamp, { signal }), [timestamp]);
  return (
    <Spin spinning={loading}>
      <ErrorAlert error={error} />
      {data && (
        <Collapse size="small" items={[
          { key: "report", label: "Report of gpbackup", children: <OutputBlock text={data.report} label="Report of gpbackup" /> },
          { key: "log", label: "Log of gpbackup", children: <OutputBlock text={data.log} label="Log of gpbackup" /> },
        ]} />
      )}
    </Spin>
  );
}

/** Everything about one backup. */
export default function BackupDetailDrawer({ timestamp, statusTag, onOpen, onOpenOperation, onRestore, onClose }: {
  timestamp: string;
  statusTag: (backup: BackupRecord) => ReactNode;
  onOpen: (timestamp: string) => void;
  onOpenOperation: (id: string) => void;
  onRestore: (backup: BackupRecord) => void;
  onClose: () => void;
}) {
  const canSeeOutput = useCan("operate");
  const canRestore = useCan("admin");
  const { data, loading, error } = useApi((signal) => getBackup(timestamp, { signal }), [timestamp]);
  const [filter, setFilter] = useState("");
  const detail = data?.backup.timestamp === timestamp ? data : null;
  const backup = detail?.backup;
  const blocker = backup ? restoreBlocker(backup) : "";
  const tables = (detail?.contents?.tables ?? []).map((table) => `${table.schema}.${table.name}`).filter((name) => name.toLowerCase().includes(filter.toLowerCase()));
  return (
    <Drawer open width="min(860px, 95vw)" title={<>Backup <span className="mono">{timestamp}</span></>} onClose={onClose}
      extra={backup && canRestore && (
        <Tooltip title={blocker}><Button type="primary" disabled={blocker !== ""} onClick={() => onRestore(backup)}>Restore…</Button></Tooltip>
      )}
    >
      <ErrorAlert error={error} />
      <Spin spinning={loading && !detail}>
        {!detail && !error && <Empty description="Reading the backup and its files" />}
        {detail && backup && (
          <Space direction="vertical" size={16} style={{ width: "100%" }}>
            <FileCheck detail={detail} />
            <Descriptions size="small" bordered column={{ xs: 1, md: 2 }} items={[
              { key: "status", label: "Status", children: statusTag(backup) },
              { key: "type", label: "Type", children: <Tag>{backup.backupType}</Tag> },
              { key: "database", label: "Database", children: backup.database },
              { key: "scope", label: "Contents", children: describeScope(backup) },
              { key: "duration", label: "Duration", children: backup.endTime ? formatDuration(backup.durationSeconds) : "–" },
              { key: "segments", label: "Segments", children: backup.segmentCount || "–" },
              { key: "directory", label: "Directory", span: "filled", children: backup.plugin
                ? `Plugin ${backup.plugin} ${backup.pluginVersion}`
                : <span className="mono" style={{ overflowWrap: "anywhere" }}>{backup.backupDir || "Data directories of the segments"}</span> },
              { key: "compression", label: "Compression", children: backup.compressed ? backup.compressionType || "yes" : "none" },
              { key: "leaf", label: "Leaf partition data", children: backup.leafPartitionData ? "Yes" : "No" },
              { key: "stats", label: "Planner statistics", children: backup.withStatistics ? "Yes" : "No" },
              { key: "version", label: "gpbackup", children: backup.backupVersion || "–" },
              { key: "needs", label: "Needs", span: "filled", children: <Links timestamps={backup.needs} onOpen={onOpen} /> },
              { key: "neededBy", label: "Needed by", span: "filled", children: <Links timestamps={detail.neededBy} onOpen={onOpen} /> },
              { key: "operation", label: "Made by", span: "filled", children: detail.operationId
                ? <Button type="link" size="small" style={{ padding: 0 }} onClick={() => onOpenOperation(detail.operationId)}>Operation {detail.operationId}</Button>
                : "Not by Command Center, or its record was removed" },
            ]} />
            {(backup.includeSchemas || backup.includeTables || backup.excludeSchemas || backup.excludeTables) && (
              <Descriptions size="small" bordered column={1} title="Filters" items={[
                { key: "is", label: "Only schemas", children: <Names names={backup.includeSchemas} /> },
                { key: "it", label: "Only tables", children: <Names names={backup.includeTables} /> },
                { key: "xs", label: "Without schemas", children: <Names names={backup.excludeSchemas} /> },
                { key: "xt", label: "Without tables", children: <Names names={backup.excludeTables} /> },
              ]} />
            )}
            {detail.contents && (
              <Collapse size="small" items={[{
                key: "tables",
                label: `Tables (${detail.contents.tables.length}) in ${detail.contents.schemas.length} schemas`,
                children: (
                  <Space direction="vertical" style={{ width: "100%" }}>
                    <Input allowClear aria-label="Find a table" placeholder="Find a table" value={filter} onChange={(event) => setFilter(event.target.value)} />
                    <div className="mono" style={{ maxHeight: 260, overflow: "auto", overflowWrap: "anywhere" }}>
                      {tables.slice(0, 500).map((name) => <div key={name}>{name}</div>)}
                      {tables.length > 500 && <Text type="secondary">and {tables.length - 500} more</Text>}
                      {tables.length === 0 && <Text type="secondary">No table matches.</Text>}
                    </div>
                  </Space>
                ),
              }]} />
            )}
            {canSeeOutput
              ? <Output timestamp={timestamp} />
              : <Text type="secondary">Operators and admins can see the report and the log.</Text>}
          </Space>
        )}
      </Spin>
    </Drawer>
  );
}
