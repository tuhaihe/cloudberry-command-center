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
import { Alert, Button, Card, Descriptions, Input, Modal, Space, Switch, Table, Tag, Tooltip, Typography, message } from "antd";
import { PlayCircleOutlined, SettingOutlined } from "@ant-design/icons";
import {
  runMaintenanceScan,
  setScanSchedule,
  type RecommendationsResponse,
  type ScanRun,
  type ScanSchedule,
  type ScannedDatabase,
} from "../api/client";
import { formatDuration } from "../format";
import { useCan } from "../hooks/useCan";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

const OUTCOMES: Record<NonNullable<ScanRun["outcome"]>, { label: string; color: string }> = {
  completed: { label: "Completed", color: "green" },
  partial: { label: "Some databases failed", color: "orange" },
  failed: { label: "Failed", color: "red" },
  out_of_time: { label: "Time window ended", color: "orange" },
  interrupted: { label: "Interrupted by a restart", color: "orange" },
};

function triggerText(run: ScanRun): string {
  if (run.trigger === "manual") return run.user ? `started by ${run.user}` : "started by hand";
  if (run.trigger === "startup") return "quick scan at the start, without the slow checks";
  return "scheduled";
}

function runSeconds(run: ScanRun): number | null {
  return run.finishedAt ? (Date.parse(run.finishedAt) - Date.parse(run.startedAt)) / 1000 : null;
}

function ScheduleModal({
  scan,
  onClose,
  onSaved,
}: {
  scan: RecommendationsResponse["scan"];
  onClose: () => void;
  onSaved: () => void;
}) {
  // The version of the schedule that this dialog shows, not of a later reload.
  const [version] = useState(scan.version);
  const [draft, setDraft] = useState<ScanSchedule>(scan.schedule);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const valid = Boolean(draft.start && draft.end) && draft.start !== draft.end;

  const save = async () => {
    setSaving(true);
    setError(null);
    try {
      await setScanSchedule(draft, version);
      message.success("Schedule saved");
      onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open
      title="Schedule of the maintenance scan"
      okText="Save"
      onOk={() => void save()}
      okButtonProps={{ disabled: !valid, loading: saving }}
      onCancel={onClose}
    >
      <ErrorAlert error={error} />
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <Space>
          <Switch
            aria-label="Scan every day"
            checked={draft.enabled}
            onChange={(enabled) => setDraft({ ...draft, enabled })}
          />
          Scan every day
        </Space>
        <Space wrap>
          <label>
            Start after{" "}
            <Input
              type="time"
              value={draft.start}
              onChange={(event) => setDraft({ ...draft, start: event.target.value })}
              style={{ width: 130 }}
            />
          </label>
          <label>
            Stop at{" "}
            <Input
              type="time"
              value={draft.end}
              onChange={(event) => setDraft({ ...draft, end: event.target.value })}
              style={{ width: 130 }}
            />
          </label>
        </Space>
        {!valid && <Text type="danger">Enter a start and an end that differ.</Text>}
        <Text type="secondary">
          Times are in the time zone of the coordinator host ({scan.timeZone}). The window can cross midnight. A scan that
          is not done at the end of the window stops; the next one starts with the databases that were left out.
        </Text>
      </Space>
    </Modal>
  );
}

/** When the maintenance scan ran, what came out of it, and when it runs next. */
export default function ScanStatusCard({ data, refresh }: { data: RecommendationsResponse; refresh: () => void }) {
  const { scan, databases, databaseErrors } = data;
  const canRun = useCan("operate");
  const canEdit = useCan("admin");
  const [editing, setEditing] = useState(false);
  const [starting, setStarting] = useState(false);
  const { running, lastRun, schedule } = scan;

  const run = async () => {
    setStarting(true);
    try {
      await runMaintenanceScan();
    } catch (err) {
      message.error(`The scan did not start: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setStarting(false);
      refresh();
    }
  };

  const runBlocked = canRun ? (running ? "A scan is running" : "") : "Needs the operator or admin role";
  let editBlocked = "";
  if (!canEdit) editBlocked = "Needs the admin role";
  else if (!scan.editable) editBlocked = "Set recommendations.state_file in the configuration file to change the schedule here";
  const outcome = lastRun?.outcome ? OUTCOMES[lastRun.outcome] : undefined;
  const warnings = databases.filter((item) => item.warnings.length > 0);

  return (
    <Card
      size="small"
      title="Maintenance scan"
      style={{ marginBottom: 16 }}
      extra={
        <Space>
          <Tooltip title={runBlocked}>
            <Button size="small" icon={<PlayCircleOutlined />} disabled={Boolean(runBlocked)} loading={starting} onClick={() => void run()}>
              Run now
            </Button>
          </Tooltip>
          <Tooltip title={editBlocked}>
            <Button size="small" icon={<SettingOutlined />} disabled={Boolean(editBlocked)} onClick={() => setEditing(true)}>
              Edit schedule
            </Button>
          </Tooltip>
        </Space>
      }
    >
      <Descriptions size="small" column={{ xs: 1, sm: 1, md: 2, lg: 2, xl: 2, xxl: 2 }}>
        <Descriptions.Item label="Last run">
          {lastRun ? (
            <Space wrap size={[8, 0]}>
              {new Date(lastRun.startedAt).toLocaleString()}
              {outcome && <Tag color={outcome.color}>{outcome.label}</Tag>}
              <Text type="secondary">
                {formatDuration(runSeconds(lastRun))}, {lastRun.done} of {lastRun.total} databases, {triggerText(lastRun)}
              </Text>
            </Space>
          ) : (
            "No scan yet"
          )}
        </Descriptions.Item>
        <Descriptions.Item label={running ? "Running now" : "Next run"}>
          {running ? (
            `${running.done} of ${running.total} databases done${running.database ? `, now ${running.database}` : ""}`
          ) : (
            <Space wrap size={[8, 0]}>
              {schedule.enabled && scan.nextRun ? new Date(scan.nextRun).toLocaleString() : "The schedule is off"}
              <Text type="secondary">
                {schedule.enabled && `window ${schedule.start}–${schedule.end} (${scan.timeZone})`}
                {scan.fromConfig && ", from config file"}
              </Text>
            </Space>
          )}
        </Descriptions.Item>
      </Descriptions>
      {lastRun?.error && <Alert type="error" showIcon message={lastRun.error} style={{ marginTop: 8 }} />}
      {databaseErrors.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginTop: 8 }}
          message="Some databases could not be scanned. What is shown for them is older."
          description={databaseErrors.map((item) => (
            <div key={item.database}>
              {item.database}: {item.error}
            </div>
          ))}
        />
      )}
      {warnings.length > 0 && (
        <Alert
          type="info"
          showIcon
          style={{ marginTop: 8 }}
          message="The last scan was not complete"
          description={warnings.map((item) => (
            <div key={item.database}>
              {item.database}: {item.warnings.join(" ")}
            </div>
          ))}
        />
      )}
      {databases.length > 0 && (
        <details style={{ marginTop: 8 }}>
          <summary style={{ cursor: "pointer" }}>Scanned databases ({databases.length})</summary>
          <Table<ScannedDatabase>
            size="small"
            style={{ marginTop: 8 }}
            dataSource={databases}
            rowKey="database"
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            columns={[
              { title: "Database", dataIndex: "database" },
              { title: "Scanned", dataIndex: "scannedAt", render: (value: string) => new Date(value).toLocaleString() },
              { title: "Duration", dataIndex: "durationMs", align: "right", render: (value: number) => formatDuration(value / 1000) },
              { title: "Tables", dataIndex: "tables", align: "right", render: (value: number) => value.toLocaleString() },
            ]}
          />
        </details>
      )}
      {editing && <ScheduleModal scan={scan} onClose={() => setEditing(false)} onSaved={refresh} />}
    </Card>
  );
}
