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
import { Alert, Button, Card, Drawer, Empty, Form, Input, Modal, Select, Space, Switch, Table, Tag, TimePicker, Tooltip, Typography, message } from "antd";
import type { ColumnsType } from "antd/es/table";
import { PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import {
  deleteUsageReport,
  getUsageReports,
  previewUsageReport,
  saveUsageReport,
  sendUsageReport,
  type ScheduledUsageReport,
  type UsageReportChannel,
  type UsageReportDefinition,
  type UsageReportRun,
} from "../api/usage";
import ErrorAlert from "../components/ErrorAlert";
import { useApi } from "../hooks/useApi";
import { browserTimezone, describeSchedule, groupLabels, groupOptions, reportedPeriod, usageMetrics, weekdays } from "../usage";

const { Text } = Typography;

const runStates: Record<UsageReportRun["status"], { label: string; color?: string }> = {
  pending: { label: "Waiting", color: "blue" },
  sending: { label: "Sending", color: "blue" },
  sent: { label: "Sent", color: "green" },
  partial: { label: "Sent to some", color: "orange" },
  failed: { label: "Not sent", color: "red" },
  unknown: { label: "Unknown", color: "orange" },
};

function formatTime(value?: string | null): string {
  return value ? dayjs(value).format("YYYY-MM-DD HH:mm") : "–";
}

/** The first and the last day of a period, in the time zone of the report. */
function formatRunPeriod(run: UsageReportRun, timezone: string): string {
  const day = (time: number) => new Date(time).toLocaleDateString("en-CA", { timeZone: timezone });
  const first = day(Date.parse(run.from));
  const last = day(Date.parse(run.to) - 1000);
  return first === last ? first : `${first} to ${last}`;
}

function RunStatus({ run }: { run: UsageReportRun }) {
  const state = runStates[run.status];
  return <Tag color={state.color}>{state.label}</Tag>;
}

function runDetail(run: UsageReportRun): string {
  if (run.status === "unknown") return `${run.error ?? ""}. The mail may have arrived. It is not sent again by itself; use "Send now" if it is missing.`;
  if (run.status === "pending" && run.nextAt) return `${run.error ? `${run.error}. ` : ""}Next attempt: ${formatTime(run.nextAt)}`;
  return run.error ?? "";
}

function RunList({ report }: { report: ScheduledUsageReport }) {
  return (
    <Table<UsageReportRun>
      size="small"
      pagination={false}
      dataSource={report.runs}
      rowKey={(run) => `${run.day ?? "now"}-${run.queuedAt}`}
      locale={{ emptyText: "Not sent yet" }}
      columns={[
        { title: "Period", key: "period", width: 210, render: (_, run) => formatRunPeriod(run, report.timezone) },
        { title: "Started by", key: "by", width: 110, render: (_, run) => (run.day ? "Schedule" : "Send now") },
        { title: "Result", key: "status", width: 120, render: (_, run) => <RunStatus run={run} /> },
        { title: "Finished", key: "finished", width: 150, render: (_, run) => formatTime(run.finishedAt) },
        { title: "Attempts", dataIndex: "attempts", width: 90 },
        { title: "Detail", key: "detail", render: (_, run) => runDetail(run) || "–" },
      ]}
    />
  );
}

function newReport(channels: UsageReportChannel[]): UsageReportDefinition {
  return {
    id: "", version: 0, name: "", enabled: true, groupBy: "role", sortBy: "cpuSeconds", frequency: "monthly",
    weekday: 1, monthDay: 1, time: "07:00", timezone: browserTimezone, channel: channels[0]?.name ?? "", recipients: [],
  };
}

// The TypeScript library of this project does not know the function yet.
const allTimezones = (Intl as unknown as { supportedValuesOf(key: "timeZone"): string[] }).supportedValuesOf("timeZone");
const timezones = Array.from(new Set(["UTC", browserTimezone, ...allTimezones]))
  .map((value) => ({ value, label: value }));

function ReportEditor({ report, channels, onClose, onSaved }: {
  report: UsageReportDefinition;
  channels: UsageReportChannel[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [form] = Form.useForm<UsageReportDefinition>();
  // A report that is not monthly has no day of the month.
  const monthDay = report.monthDay || 1;
  const [busy, setBusy] = useState<"save" | "preview" | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [preview, setPreview] = useState<{ subject: string; html: string; fileName: string } | null>(null);
  const frequency = Form.useWatch("frequency", form) ?? report.frequency;
  const channel = Form.useWatch("channel", form) ?? report.channel;
  const allowed = channels.find((item) => item.name === channel)?.recipients ?? [];

  const submit = async (action: "save" | "preview") => {
    let values: UsageReportDefinition;
    try {
      values = await form.validateFields();
    } catch {
      return; // the form shows what is missing
    }
    const definition = {
      ...values, id: report.id, version: report.version,
      weekday: values.weekday ?? report.weekday, monthDay: values.monthDay ?? monthDay,
    };
    setBusy(action);
    setError(null);
    try {
      if (action === "preview") {
        setPreview(await previewUsageReport(definition));
        return;
      }
      await saveUsageReport(definition);
      message.success("Report saved");
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setBusy(null);
    }
  };

  return (
    <Drawer
      open
      width={560}
      onClose={onClose}
      title={report.id ? "Edit report" : "New report"}
      footer={
        <Space>
          <Button type="primary" loading={busy === "save"} disabled={busy !== null} onClick={() => void submit("save")}>Save</Button>
          <Button loading={busy === "preview"} disabled={busy !== null} onClick={() => void submit("preview")}>Preview</Button>
          <Button onClick={onClose}>Cancel</Button>
        </Space>
      }
    >
      <ErrorAlert error={error} />
      <Form form={form} layout="vertical" initialValues={{ ...report, monthDay }} requiredMark={false}>
        <Form.Item name="name" label="Name" extra="The subject of the mail starts with it."
          rules={[{ required: true, whitespace: true, message: "Enter a name" }]}
        >
          <Input maxLength={100} />
        </Form.Item>
        <Form.Item name="enabled" label="Send on schedule" valuePropName="checked">
          <Switch />
        </Form.Item>
        <Space size={16} align="start">
          <Form.Item name="groupBy" label="Group by">
            <Select options={groupOptions} style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="sortBy" label="Rank and share by">
            <Select options={usageMetrics.map(({ key, label }) => ({ value: key, label }))} style={{ width: 200 }} />
          </Form.Item>
        </Space>
        <Space size={16} align="start" wrap>
          <Form.Item name="frequency" label="Send" extra={`Reports ${reportedPeriod[frequency]}.`}>
            <Select style={{ width: 200 }} options={[
              { value: "daily", label: "Every day" },
              { value: "weekly", label: "Every week" },
              { value: "monthly", label: "Every month" },
            ]} />
          </Form.Item>
          {frequency === "weekly" && (
            <Form.Item name="weekday" label="Day of the week">
              <Select style={{ width: 140 }} options={weekdays.map((label, value) => ({ value, label }))} />
            </Form.Item>
          )}
          {frequency === "monthly" && (
            <Form.Item name="monthDay" label="Day of the month">
              <Select style={{ width: 140 }} options={Array.from({ length: 28 }, (_, index) => ({ value: index + 1, label: String(index + 1) }))} />
            </Form.Item>
          )}
        </Space>
        <Space size={16} align="start">
          <Form.Item name="time" label="Time" rules={[{ required: true, message: "Enter a time" }]}
            getValueProps={(value?: string) => ({ value: value ? dayjs(`2000-01-01T${value}`) : null })}
            getValueFromEvent={(value: dayjs.Dayjs | null) => value?.format("HH:mm")}
          >
            <TimePicker format="HH:mm" needConfirm={false} style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="timezone" label="Time zone" extra="Also decides where a day starts.">
            <Select showSearch options={timezones} style={{ width: 260 }} />
          </Form.Item>
        </Space>
        <Form.Item name="channel" label="E-mail channel" rules={[{ required: true, message: "Choose a channel" }]}>
          <Select options={channels.map(({ name }) => ({ value: name, label: name }))}
            onChange={() => form.setFieldValue("recipients", [])}
          />
        </Form.Item>
        <Form.Item name="recipients" label="Recipients"
          extra="Only addresses from the to and report_to settings of the channel in the configuration file."
          rules={[{ required: true, type: "array", min: 1, message: "Choose at least one recipient" }]}
        >
          <Select mode="multiple" options={allowed.map((value) => ({ value, label: value }))} />
        </Form.Item>
      </Form>
      <Modal open={preview !== null} width={1100} footer={null} onCancel={() => setPreview(null)} title="Preview, nothing was sent">
        {preview && (
          <>
            <div><Text type="secondary">Subject: </Text>{preview.subject}</div>
            <div style={{ marginBottom: 12 }}><Text type="secondary">Attachment: </Text>{preview.fileName}</div>
            <iframe title="Preview of the mail" sandbox="" srcDoc={preview.html}
              style={{ width: "100%", height: "60vh", border: "1px solid var(--cc-border)", background: "#ffffff" }}
            />
          </>
        )}
      </Modal>
    </Drawer>
  );
}

export default function UsageReportsTab() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getUsageReports({ signal }), [], 30_000);
  const [editing, setEditing] = useState<UsageReportDefinition | null>(null);

  if (data && !data.available) {
    return <Alert type="info" showIcon message="Scheduled reports are not available" description={data.message} />;
  }
  const channels = data?.channels ?? [];

  const act = (action: () => Promise<unknown>, done: string) => async () => {
    try {
      await action();
      message.success(done);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err), 8);
    } finally {
      refresh();
    }
  };
  const confirmSend = (report: ScheduledUsageReport) => Modal.confirm({
    title: `Send "${report.name}" now?`,
    content: `The report for ${reportedPeriod[report.frequency]} goes to ${report.recipients.join(", ")}. The schedule does not change.`,
    okText: "Send now",
    onOk: act(() => sendUsageReport(report.id), "Report sent"),
  });
  const confirmDelete = (report: ScheduledUsageReport) => Modal.confirm({
    title: `Delete "${report.name}"?`,
    content: "The report is no longer sent, and the list of its past runs is removed.",
    okText: "Delete",
    okType: "danger",
    onOk: act(() => deleteUsageReport(report.id, report.version), "Report deleted"),
  });

  const columns: ColumnsType<ScheduledUsageReport> = [
    {
      title: "Report",
      key: "name",
      render: (_, report) => (
        <>
          <Text strong>{report.name}</Text>
          <div><Text type="secondary" style={{ fontSize: 12 }}>By {groupLabels[report.groupBy].toLowerCase()}, {reportedPeriod[report.frequency]}</Text></div>
        </>
      ),
    },
    { title: "Schedule", key: "schedule", render: (_, report) => describeSchedule(report) },
    {
      title: "Recipients",
      key: "recipients",
      render: (_, report) => (
        <>
          {report.recipients.join(", ")}
          {report.problem && <div><Text type="danger" style={{ fontSize: 12 }}>Cannot be sent: {report.problem}</Text></div>}
        </>
      ),
    },
    { title: "Next", key: "next", width: 150, render: (_, report) => (report.enabled ? formatTime(report.nextAt) : <Tag>Off</Tag>) },
    {
      title: "Last result",
      key: "last",
      width: 140,
      render: (_, report) => {
        const last = report.runs[0];
        return last ? <Tooltip title={runDetail(last)}><span><RunStatus run={last} /></span></Tooltip> : "Not sent yet";
      },
    },
    {
      title: "Actions",
      key: "actions",
      width: 210,
      render: (_, report) => (
        <Space size={0}>
          <Button type="link" size="small" onClick={() => setEditing(report)}>Edit</Button>
          <Button type="link" size="small" onClick={() => confirmSend(report)}>Send now</Button>
          <Button type="link" size="small" danger onClick={() => confirmDelete(report)}>Delete</Button>
        </Space>
      ),
    },
  ];

  return (
    <>
      <ErrorAlert error={error} />
      {data && channels.length === 0 && (
        <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="No e-mail channel is configured"
          description="Add a channel of type email to alerts.notifications.channels in the configuration file, with the allowed addresses in report_to, and restart the coordinator."
        />
      )}
      <Card
        title="Scheduled reports"
        extra={
          <Space>
            <Button icon={<ReloadOutlined />} loading={refreshing} onClick={refresh}>Refresh</Button>
            <Button type="primary" icon={<PlusOutlined />} disabled={channels.length === 0} onClick={() => setEditing(newReport(channels))}>
              New report
            </Button>
          </Space>
        }
      >
        <Text type="secondary" style={{ display: "block", marginBottom: 12 }}>
          Sent by e-mail as a summary with a CSV file, without SQL text. Times in the table are in your time zone ({browserTimezone}).
        </Text>
        <Table<ScheduledUsageReport>
          size="small"
          loading={loading}
          dataSource={data?.reports ?? []}
          columns={columns}
          rowKey="id"
          pagination={false}
          scroll={{ x: 1100 }}
          expandable={{ expandedRowRender: (report) => <RunList report={report} /> }}
          locale={{ emptyText: <Empty description="No scheduled reports yet" /> }}
        />
      </Card>
      {editing && (
        <ReportEditor
          key={editing.id || "new"}
          report={editing}
          channels={channels}
          onClose={() => setEditing(null)}
          onSaved={() => { setEditing(null); refresh(); }}
        />
      )}
    </>
  );
}
