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

import { useEffect, useState } from "react";
import { Alert, Button, Checkbox, Divider, Drawer, Empty, Input, InputNumber, Modal, Select, Space, Spin, Table, Tag, TimePicker, Tooltip, Typography, message } from "antd";
import type { ColumnsType } from "antd/es/table";
import { PlusOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import {
  deleteBackupSchedule, getBackupSchedules, previewBackupCleanup, previewSchedule, saveBackupSchedule, startBackupCleanup,
  type BackupChain, type BackupRecord, type BackupRun, type BackupSchedule, type BackupScheduleView, type Operation, type OperationsStatus, type SchedulePreview,
} from "../api/client";
import { isAbortError } from "../api/http";
import { afterPause, backupForm, backupOptions, describeBackupSchedule, formatInZone, newBackupForm, newSchedule, runLabels } from "../backups";
import BackupOptionsFields, { Field } from "../components/BackupOptionsFields";
import ErrorAlert from "../components/ErrorAlert";
import StartOperationModal from "../components/StartOperationModal";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { timezones, weekdays } from "../usage";

const { Text, Paragraph } = Typography;

function RunTag({ run }: { run: BackupRun }) {
  const { label, color } = runLabels[run.state];
  return <Tag color={color}>{label}</Tag>;
}

function Chains({ chains }: { chains: BackupChain[] }) {
  return (
    <Table<BackupChain>
      size="small"
      rowKey="full"
      dataSource={chains}
      pagination={{ pageSize: 10, hideOnSinglePage: true }}
      scroll={{ x: 700 }}
      locale={{ emptyText: "This schedule has made no backup yet." }}
      columns={[
        { title: "Full backup", dataIndex: "full", width: 150, render: (value: string) => <span className="mono">{value}</span> },
        { title: "Incremental backups", dataIndex: "incrementals", width: 160, render: (list: string[]) => list.length || "–" },
        { title: "Result", dataIndex: "delete", width: 100, render: (gone: boolean) => (gone ? <Tag color="red">Delete</Tag> : <Tag color="green">Keep</Tag>) },
        { title: "Reason", dataIndex: "reason" },
      ]}
    />
  );
}

function PreviewBox({ schedule }: { schedule: () => BackupSchedule }) {
  const [state, setState] = useState<{ preview?: SchedulePreview; error?: string }>({});
  let request: BackupSchedule | null = null;
  let missing = "";
  try {
    request = schedule();
  } catch (err) {
    missing = err instanceof Error ? err.message : String(err);
  }
  const key = JSON.stringify(request);
  useEffect(() => {
    setState({});
    const body = JSON.parse(key) as BackupSchedule | null;
    if (!body) return;
    const controller = new AbortController();
    // The name does not matter for the preview, but it must not be empty.
    afterPause(controller.signal, () => previewSchedule({ ...body, name: body.name.trim() || "new" }, { signal: controller.signal })).then(
      (preview) => setState({ preview }),
      (err: unknown) => { if (!isAbortError(err)) setState({ error: err instanceof Error ? err.message : String(err) }); },
    );
    return () => controller.abort();
  }, [key]);

  if (missing) return <Text type="secondary">{missing}</Text>;
  if (state.error) return <Alert type="error" showIcon message={state.error} />;
  const { preview } = state;
  if (!preview || !request) return <Spin size="small" />;
  const timezone = request.timezone;
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <div>Next runs: {preview.next.map((at) => formatInZone(at, timezone)).join(", ")}</div>
      {!!preview.blockers?.length && <Alert type="error" showIcon message="It would fail now" description={preview.blockers.join(" ")} />}
      {preview.changes?.map((line) => <div key={line}>{line}</div>)}
      {preview.commands?.map((command) => <Paragraph key={command} copyable className="mono" style={{ margin: 0, overflowWrap: "anywhere" }}>{command}</Paragraph>)}
      {!!preview.warnings?.length && (
        <Alert type="warning" showIcon message="Good to know" description={<ul style={{ margin: 0, paddingInlineStart: 20 }}>{preview.warnings.map((line) => <li key={line}>{line}</li>)}</ul>} />
      )}
      {request.retention.enabled && <div><Text strong>What retention would do now</Text><Chains chains={preview.chains} /></div>}
    </Space>
  );
}

function ScheduleDrawer({ schedule, last, onClose, onSaved }: {
  schedule: BackupSchedule | null;
  last?: BackupRecord;
  onClose: () => void;
  onSaved: () => void;
}) {
  const initial = schedule ?? newSchedule();
  // The server leaves out what does not apply. The form needs a value.
  const [value, setValue] = useState<BackupSchedule>(() => ({
    ...initial, weekdays: initial.weekdays ?? [0], monthDay: initial.monthDay || 1, fullEveryDays: initial.fullEveryDays || 7,
    retention: { enabled: initial.retention.enabled, keepDays: initial.retention.keepDays || 30, keepFull: initial.retention.keepFull || 2 },
  }));
  const [form, setForm] = useState(() => (schedule ? backupForm(schedule.options) : newBackupForm(last)));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const set = (changes: Partial<BackupSchedule>) => setValue({ ...value, ...changes });
  const request = (): BackupSchedule => ({ ...value, options: backupOptions(form) });

  const save = async () => {
    setSaving(true);
    setError(null);
    try {
      if (!value.name.trim()) throw new Error("Enter a name.");
      await saveBackupSchedule(request());
      message.success("Schedule saved");
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Drawer open width="min(820px, 95vw)" title={schedule ? `Edit "${schedule.name}"` : "New backup schedule"} onClose={onClose} maskClosable={false}
      footer={<Space><Button type="primary" loading={saving} onClick={() => void save()}>Save</Button><Button onClick={onClose}>Cancel</Button></Space>}
    >
      <Space direction="vertical" size={12} style={{ width: "100%" }}>
        <ErrorAlert error={error} />
        <Field label="Name"><Input aria-label="Name" maxLength={100} value={value.name} onChange={(event) => set({ name: event.target.value })} /></Field>
        <Space size={16} wrap align="start">
          <Field label="Repeat">
            <Select aria-label="Repeat" style={{ width: 150 }} value={value.frequency} onChange={(frequency) => set({ frequency })}
              options={[{ value: "daily", label: "Every day" }, { value: "weekly", label: "Every week" }, { value: "monthly", label: "Every month" }]} />
          </Field>
          {value.frequency === "weekly" && (
            <Field label="Days">
              <Select mode="multiple" aria-label="Days" style={{ minWidth: 220 }} value={value.weekdays} onChange={(days) => set({ weekdays: days })}
                options={weekdays.map((label, day) => ({ value: day, label }))} />
            </Field>
          )}
          {value.frequency === "monthly" && (
            <Field label="Day of the month"><InputNumber aria-label="Day of the month" min={1} max={28} precision={0} value={value.monthDay} onChange={(monthDay) => set({ monthDay: monthDay ?? 1 })} /></Field>
          )}
          <Field label="Time">
            <TimePicker aria-label="Time" format="HH:mm" needConfirm={false} allowClear={false} value={dayjs(`2000-01-01T${value.time}`)}
              onChange={(time) => time && set({ time: time.format("HH:mm") })} />
          </Field>
          <Field label="Time zone">
            <Select showSearch aria-label="Time zone" style={{ width: 230 }} options={timezones} value={value.timezone} onChange={(timezone) => set({ timezone })} />
          </Field>
          <Field label="May start late by (minutes)">
            <InputNumber aria-label="May start late by (minutes)" min={1} max={1440} precision={0} value={value.lateMinutes} onChange={(minutes) => set({ lateMinutes: minutes ?? 60 })} />
          </Field>
        </Space>
        <Text type="secondary">
          While another backup or restore runs, or Command Center is down, the backup waits for that time. After it, the run is missed: it does not start, and there is an alert.
        </Text>
        <Divider style={{ margin: 0 }} />
        <BackupOptionsFields value={form} onChange={setForm} />
        {form.type === "incremental" && (
          <Field label="Full backup every (days)" hint="There is also a full backup when no earlier one of this schedule fits.">
            <InputNumber aria-label="Full backup every (days)" min={1} max={366} precision={0} value={value.fullEveryDays} onChange={(days) => set({ fullEveryDays: days ?? 7 })} />
          </Field>
        )}
        <Divider style={{ margin: 0 }} />
        <Checkbox checked={value.retention.enabled} onChange={(event) => set({ retention: { ...value.retention, enabled: event.target.checked } })}>
          Delete old backups of this schedule after each successful backup
        </Checkbox>
        {value.retention.enabled && (
          <Space size={16} wrap align="start">
            <Field label="Keep for (days)" hint="Counts from the latest incremental backup.">
              <InputNumber aria-label="Keep for (days)" min={1} max={3650} precision={0} value={value.retention.keepDays}
                onChange={(keepDays) => set({ retention: { ...value.retention, keepDays: keepDays ?? 30 } })} />
            </Field>
            <Field label="Always keep the latest" hint="Full backups, each with its incremental ones.">
              <InputNumber aria-label="Always keep the latest" min={1} max={1000} precision={0} value={value.retention.keepFull}
                onChange={(keepFull) => set({ retention: { ...value.retention, keepFull: keepFull ?? 2 } })} />
            </Field>
          </Space>
        )}
        <Divider style={{ margin: 0 }} />
        <Text strong>Preview</Text>
        <PreviewBox schedule={request} />
      </Space>
    </Drawer>
  );
}

function Runs({ schedule, onOpenBackup, onOpenOperation }: {
  schedule: BackupScheduleView;
  onOpenBackup: (timestamp: string) => void;
  onOpenOperation: (id: string) => void;
}) {
  return (
    <Table<BackupRun>
      size="small"
      rowKey="planned"
      dataSource={schedule.runs}
      pagination={false}
      scroll={{ x: 900 }}
      locale={{ emptyText: "It has not run yet." }}
      columns={[
        { title: "Planned", dataIndex: "planned", width: 230, render: (value: string) => formatInZone(value, schedule.timezone) },
        { title: "Result", key: "state", width: 110, render: (_, run) => <RunTag run={run} /> },
        { title: "Backup", dataIndex: "timestamp", width: 160, render: (timestamp?: string) => (timestamp
          ? <Button type="link" size="small" style={{ padding: 0 }} className="mono" onClick={() => onOpenBackup(timestamp)}>{timestamp}</Button> : "–") },
        { title: "Detail", dataIndex: "message", render: (text: string) => text || "–" },
        { title: "Operation", dataIndex: "operationId", width: 110, render: (id?: string) => (id
          ? <Button type="link" size="small" style={{ padding: 0 }} onClick={() => onOpenOperation(id)}>Open</Button> : "–") },
      ]}
    />
  );
}

export default function BackupSchedulesTab({ status, last, onStarted, onOpenBackup, onOpenOperation }: {
  status: OperationsStatus | null;
  last?: BackupRecord;
  onStarted: (operation: Operation) => void;
  onOpenBackup: (timestamp: string) => void;
  onOpenOperation: (id: string) => void;
}) {
  const canChange = useCan("admin");
  const { data, loading, error, refresh } = useApi((signal) => getBackupSchedules({ signal }), [], 15_000);
  const [editing, setEditing] = useState<{ schedule: BackupSchedule | null } | null>(null);
  const [cleaning, setCleaning] = useState<BackupScheduleView | null>(null);
  const readOnly = data?.readOnly ?? "";

  const act = async (action: () => Promise<unknown>, done: string) => {
    try {
      await action();
      message.success(done);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err), 8);
    } finally {
      refresh();
    }
  };
  const definition = ({ nextAt: _nextAt, runs: _runs, ...schedule }: BackupScheduleView): BackupSchedule => schedule;
  const confirmDelete = (schedule: BackupScheduleView) => Modal.confirm({
    title: `Delete the schedule "${schedule.name}"?`,
    content: "No more backups are made for it. The backups that it made stay, but retention no longer deletes them.",
    okText: "Delete schedule",
    okButtonProps: { danger: true },
    onOk: () => act(() => deleteBackupSchedule(schedule.id, schedule.version), "Schedule deleted"),
  });

  const columns: ColumnsType<BackupScheduleView> = [
    { title: "Schedule", dataIndex: "name", width: 130, render: (name: string) => <Text strong>{name}</Text> },
    { title: "Backup", key: "backup", width: 110, render: (_, { options }) => (
      <>{options.database}<div><Text type="secondary" style={{ fontSize: 12 }}>{options.type === "full" ? "Full" : "Incremental"}{options.schemas ? `, ${options.schemas.length} schemas` : options.tables ? `, ${options.tables.length} tables` : ""}</Text></div></>
    ) },
    { title: "When", key: "when", width: 140, render: (_, schedule) => describeBackupSchedule(schedule) },
    { title: "Next run", key: "next", width: 140, render: (_, schedule) => (schedule.enabled ? formatInZone(schedule.nextAt, schedule.timezone) : <Tag>Paused</Tag>) },
    { title: "Last run", key: "last", width: 150, render: (_, { runs: [run], timezone }) => (run
      ? <Tooltip title={run.message}><Space size={4} wrap><RunTag run={run} />{formatInZone(run.planned, timezone)}</Space></Tooltip> : "–") },
    { title: "Retention", key: "retention", width: 110, render: (_, { retention }) => (retention.enabled ? `${retention.keepDays} ${retention.keepDays === 1 ? "day" : "days"}, at least ${retention.keepFull} full` : "Keeps all") },
    ...(canChange ? [{
      title: "Actions", key: "actions", width: 150, render: (_: unknown, schedule: BackupScheduleView) => (
        <Space size={0} wrap onClick={(event) => event.stopPropagation()}>
          <Button type="link" size="small" disabled={readOnly !== ""} onClick={() => setEditing({ schedule: definition(schedule) })}>Edit</Button>
          <Button type="link" size="small" disabled={readOnly !== ""}
            onClick={() => void act(() => saveBackupSchedule({ ...definition(schedule), enabled: !schedule.enabled }), schedule.enabled ? "Schedule paused" : "Schedule resumed")}>
            {schedule.enabled ? "Pause" : "Resume"}
          </Button>
          {schedule.retention.enabled && <Button type="link" size="small" onClick={() => setCleaning(schedule)}>Clean up…</Button>}
          <Button type="link" size="small" danger disabled={readOnly !== ""} onClick={() => confirmDelete(schedule)}>Delete</Button>
        </Space>
      ),
    }] : []),
  ];

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      {readOnly && <Alert type="info" showIcon message="No schedule runs, and none can be changed" description={readOnly} />}
      {canChange && <Button type="primary" icon={<PlusOutlined />} disabled={!data || readOnly !== ""} onClick={() => setEditing({ schedule: null })}>New schedule</Button>}
      <Table<BackupScheduleView>
        size="small"
        rowKey="id"
        loading={loading}
        dataSource={data?.schedules ?? []}
        columns={columns}
        pagination={{ pageSize: 20, hideOnSinglePage: true }}
        scroll={{ x: 960 }}
        locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="There is no backup schedule." /> }}
        expandable={{ expandedRowRender: (schedule) => <Runs schedule={schedule} onOpenBackup={onOpenBackup} onOpenOperation={onOpenOperation} /> }}
      />
      {editing && (
        <ScheduleDrawer schedule={editing.schedule} last={last} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); refresh(); }} />
      )}
      {cleaning && (
        <StartOperationModal
          title={`Delete old backups of "${cleaning.name}"`}
          okText="Delete backups"
          danger
          status={status}
          previewKey={cleaning.id}
          loadPreview={(signal) => previewBackupCleanup(cleaning.id, { signal })}
          details={(preview) => <Chains chains={preview.chains} />}
          start={(request) => startBackupCleanup(cleaning.id, request)}
          onStarted={(operation) => { setCleaning(null); onStarted(operation); }}
          onClose={() => setCleaning(null)}
        />
      )}
    </Space>
  );
}
