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
import { Input, InputNumber, Radio, Space, Table, Typography } from "antd";
import {
  previewRecovery,
  startRecovery,
  type InterruptedSession,
  type Operation,
  type OperationsStatus,
  type RecoveryMode,
  type RecoveryRequest,
  type RecoverySegment,
  type RecoveryState,
  type SegmentPlan,
} from "../api/client";
import { formatBytes, formatDuration } from "../format";
import StartOperationModal from "../components/StartOperationModal";

const { Text } = Typography;

export interface RecoveryModalProps {
  state: RecoveryState;
  status: OperationsStatus | null;
  onStarted: (operation: Operation) => void;
  onClose: () => void;
}

export function failedHosts(segments: RecoverySegment[]): string[] {
  return [...new Set(segments.map((segment) => segment.host))].sort();
}

/** Says what is copied. An incremental recovery copies less than the whole segment. */
export function copySize(bytes: number | null, mode: RecoveryMode): string {
  if (bytes === null) return "Not known";
  return mode === "full" ? `About ${formatBytes(bytes)}` : `Up to ${formatBytes(bytes)}`;
}

const MODES: { value: RecoveryMode; label: string; hint: string }[] = [
  { value: "incremental", label: "Incremental", hint: "Copies what changed since the failure. The fastest way; the data directory must still be there." },
  { value: "differential", label: "Differential", hint: "Compares all files and copies the ones that differ." },
  { value: "full", label: "Full", hint: "Copies everything again and overwrites the data directory. Use it when the data is lost or damaged." },
];

function PlanTable({ segments, mode }: { segments: SegmentPlan[]; mode: RecoveryMode }) {
  return (
    <Table<SegmentPlan>
      size="small"
      rowKey="dbid"
      dataSource={segments}
      pagination={{ pageSize: 10, hideOnSinglePage: true }}
      scroll={{ x: 640 }}
      columns={[
        { title: "Segment", dataIndex: "content", width: 80 },
        {
          title: "Recover on",
          key: "target",
          width: 140,
          render: (_, row) => (row.newHost ? `${row.newHost}:${row.newPort} (was ${row.host}:${row.port})` : `${row.host}:${row.port}`),
        },
        { title: "Copy from", dataIndex: "peer", width: 120, render: (peer: string) => peer || "—" },
        { title: "Data to copy", dataIndex: "bytes", width: 150, render: (bytes: number | null) => copySize(bytes, mode) },
        {
          title: "Check",
          dataIndex: "problem",
          render: (problem: string) => (problem ? <Text type="danger">Not possible: {problem}</Text> : "OK"),
        },
      ]}
    />
  );
}

export function RecoverModal({ state, status, onStarted, onClose }: RecoveryModalProps) {
  // The list must not change under the hands of the user.
  const [down] = useState(state.down);
  const all = down.map((segment) => segment.dbid);
  const [selected, setSelected] = useState(all);
  const [mode, setMode] = useState<RecoveryMode>("incremental");
  const [moving, setMoving] = useState(false);
  const [typedHosts, setTypedHosts] = useState<Record<string, string>>({});
  const [newHosts, setNewHosts] = useState<Record<string, string>>({});
  const [differential, setDifferential] = useState<boolean | null>(null);
  const hosts = failedHosts(down);
  const missing = moving ? hosts.filter((host) => !newHosts[host]) : [];
  const request: RecoveryRequest = moving
    ? { action: "recover", dbids: all, mode: "full", newHosts }
    : { action: "recover", dbids: selected, mode };

  return (
    <StartOperationModal
      title="Recover failed segments"
      okText="Start recovery"
      danger={request.mode === "full"}
      status={status}
      previewKey={JSON.stringify(request)}
      loadPreview={async (signal) => {
        if (missing.length > 0) throw new Error(`Enter a new host for ${missing.join(", ")}.`);
        const preview = await previewRecovery(request, { signal });
        setDifferential(preview.differential);
        return preview;
      }}
      start={(confirmation) => startRecovery({ ...request, ...confirmation })}
      onStarted={onStarted}
      onClose={onClose}
      details={(preview) => <PlanTable segments={preview.segments} mode={request.mode ?? "full"} />}
      options={(
        <>
          <div>
            <Text strong id="recovery-place">Where</Text>
            <div>
              <Radio.Group aria-labelledby="recovery-place" value={moving} onChange={(event) => setMoving(event.target.value as boolean)}>
                <Radio value={false}>On the same hosts</Radio>
                <Radio value>On another host</Radio>
              </Radio.Group>
            </div>
          </div>
          {moving ? (
            <div>
              <Text type="secondary">
                All failed segments of a host move together, to the same directories, with a full copy. The new host needs the same database
                software and SSH access for the database owner.
              </Text>
              {hosts.map((host) => (
                <label key={host} style={{ display: "block", marginTop: 8 }}>
                  New host for <Text code>{host}</Text>
                  <Input
                    value={typedHosts[host] ?? ""}
                    placeholder="Host name"
                    autoComplete="off"
                    onChange={(event) => setTypedHosts({ ...typedHosts, [host]: event.target.value })}
                    onBlur={() => setNewHosts({ ...newHosts, [host]: (typedHosts[host] ?? "").trim() })}
                    onPressEnter={() => setNewHosts({ ...newHosts, [host]: (typedHosts[host] ?? "").trim() })}
                  />
                </label>
              ))}
            </div>
          ) : (
            <>
              <div>
                <Text strong id="recovery-mode" style={{ display: "block" }}>How</Text>
                <Radio.Group aria-labelledby="recovery-mode" value={mode} onChange={(event) => setMode(event.target.value as RecoveryMode)}>
                  <Space direction="vertical" size={2}>
                    {MODES.map(({ value, label, hint }) => {
                      const off = value === "differential" && differential !== true;
                      return (
                        <Radio key={value} value={value} disabled={off}>
                          {label}{" "}
                          <Text type="secondary">
                            {hint}{off && differential === false && " The gprecoverseg of this version cannot do it."}
                          </Text>
                        </Radio>
                      );
                    })}
                  </Space>
                </Radio.Group>
              </div>
              {down.length > 1 && (
                <Table<RecoverySegment>
                  size="small"
                  rowKey="dbid"
                  dataSource={down}
                  pagination={{ pageSize: 10, hideOnSinglePage: true }}
                  rowSelection={{ selectedRowKeys: selected, preserveSelectedRowKeys: true, onChange: (keys) => setSelected(keys.map(Number).sort((a, b) => a - b)) }}
                  columns={[
                    { title: "Failed segment", dataIndex: "content" },
                    { title: "Host", key: "host", render: (_, segment) => `${segment.host}:${segment.port}` },
                    { title: "Data directory", dataIndex: "dataDir" },
                  ]}
                />
              )}
            </>
          )}
        </>
      )}
    />
  );
}

function SessionTable({ sessions }: { sessions: InterruptedSession[] }) {
  if (sessions.length === 0) return <Text>No query and no open transaction runs now.</Text>;
  return (
    <div>
      <Text strong>{sessions.length === 1 ? "1 session is" : `${sessions.length} sessions are`} at work now and can fail</Text>
      <Table<InterruptedSession>
        size="small"
        rowKey="id"
        dataSource={sessions}
        pagination={{ pageSize: 5, hideOnSinglePage: true }}
        scroll={{ x: 700 }}
        columns={[
          { title: "Session", dataIndex: "id", width: 80 },
          { title: "User", dataIndex: "user", width: 120 },
          { title: "Database", dataIndex: "database", width: 120 },
          { title: "State", dataIndex: "state", width: 150 },
          { title: "Transaction time", dataIndex: "seconds", width: 130, render: (seconds: number) => formatDuration(seconds) },
          { title: "Query", dataIndex: "query", ellipsis: true, render: (query: string) => <span className="mono">{query}</span> },
        ]}
      />
    </div>
  );
}

export function RebalanceModal({ status, onStarted, onClose }: RecoveryModalProps) {
  const request: RecoveryRequest = { action: "rebalance" };
  return (
    <StartOperationModal
      title="Rebalance the cluster"
      okText="Start rebalance"
      danger
      status={status}
      previewKey="rebalance"
      loadPreview={(signal) => previewRecovery(request, { signal })}
      start={(confirmation) => startRecovery({ ...request, ...confirmation })}
      onStarted={onStarted}
      onClose={onClose}
      details={(preview) => (
        <>
          <Table<SegmentPlan>
            size="small"
            rowKey="dbid"
            dataSource={preview.segments}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            columns={[
              { title: "Segment", dataIndex: "content", width: 80 },
              { title: "Primary now", key: "now", render: (_, row) => `${row.host}:${row.port}` },
              { title: "Primary afterwards", dataIndex: "peer", render: (peer: string) => peer || "—" },
            ]}
          />
          <SessionTable sessions={preview.sessions} />
        </>
      )}
    />
  );
}

export function StartStandbyModal({ status, onStarted, onClose }: RecoveryModalProps) {
  const request: RecoveryRequest = { action: "standby-start" };
  return (
    <StartOperationModal
      title="Start the standby coordinator"
      okText="Start standby"
      status={status}
      previewKey="standby-start"
      loadPreview={(signal) => previewRecovery(request, { signal })}
      start={(confirmation) => startRecovery({ ...request, ...confirmation })}
      onStarted={onStarted}
      onClose={onClose}
    />
  );
}

export function CreateStandbyModal({ state, status, onStarted, onClose }: RecoveryModalProps) {
  const like = state.standby ?? state.coordinator;
  const [typed, setTyped] = useState({
    standbyHost: state.standby?.host ?? "",
    standbyPort: like?.port ?? null,
    standbyDataDir: like?.dataDir ?? "",
  });
  const [form, setForm] = useState(typed);
  const commit = () => setForm({ ...typed, standbyHost: typed.standbyHost.trim(), standbyDataDir: typed.standbyDataDir.trim() });
  const request: RecoveryRequest = { action: "standby-create", ...form, standbyPort: form.standbyPort ?? 0 };
  return (
    <StartOperationModal
      title={state.standby ? "Create the standby coordinator again" : "Create a standby coordinator"}
      okText={state.standby ? "Remove and create" : "Create standby"}
      danger={state.standby !== null}
      status={status}
      previewKey={JSON.stringify(request)}
      loadPreview={async (signal) => {
        if (!form.standbyHost || !form.standbyDataDir || !form.standbyPort) throw new Error("Enter the host, port and data directory.");
        return previewRecovery(request, { signal });
      }}
      start={(confirmation) => startRecovery({ ...request, ...confirmation })}
      onStarted={onStarted}
      onClose={onClose}
      options={(
        <Space wrap align="start">
          <label>
            Host
            <Input value={typed.standbyHost} autoComplete="off" style={{ display: "block", width: 220 }}
              onChange={(event) => setTyped({ ...typed, standbyHost: event.target.value })} onBlur={commit} onPressEnter={commit} />
          </label>
          <label>
            Port
            <InputNumber value={typed.standbyPort} min={1024} max={65535} precision={0} style={{ display: "block", width: 110 }}
              onChange={(port) => setTyped({ ...typed, standbyPort: port })} onBlur={commit} onPressEnter={commit} />
          </label>
          <label>
            Data directory
            <Input value={typed.standbyDataDir} autoComplete="off" style={{ display: "block", width: 380 }}
              onChange={(event) => setTyped({ ...typed, standbyDataDir: event.target.value })} onBlur={commit} onPressEnter={commit} />
          </label>
        </Space>
      )}
    />
  );
}
