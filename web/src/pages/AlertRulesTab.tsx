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

import { useEffect, useRef, useState } from "react";
import {
  Alert,
  Button,
  Drawer,
  Dropdown,
  Form,
  Input,
  InputNumber,
  Modal,
  Radio,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
  type InputRef,
} from "antd";
import { CopyOutlined, DeleteOutlined, EditOutlined, PlusOutlined } from "@ant-design/icons";
import {
  deleteAlertRule,
  muteAlertRule,
  previewAlertRule,
  saveAlertRule,
  type AlertRuleInput,
  type AlertRuleView,
  type AlertsResponse,
} from "../api/client";
import { ApiError } from "../api/http";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { formatBytes, formatDuration } from "../format";

const { Text } = Typography;

type ScaledUnit = "seconds" | "bytes";

const UNITS: Record<ScaledUnit, Array<{ label: string; factor: number }>> = {
  seconds: [
    { label: "seconds", factor: 1 },
    { label: "minutes", factor: 60 },
    { label: "hours", factor: 3600 },
  ],
  bytes: [
    { label: "MB", factor: 1024 ** 2 },
    { label: "GB", factor: 1024 ** 3 },
    { label: "TB", factor: 1024 ** 4 },
  ],
};

const MUTE_CHOICES = [
  { label: "1 hour", minutes: 60 },
  { label: "4 hours", minutes: 4 * 60 },
  { label: "1 day", minutes: 24 * 60 },
  { label: "7 days", minutes: 7 * 24 * 60 },
];

export function formatRuleValue(value: number, unit: string): string {
  if (unit === "seconds") return formatDuration(value);
  if (unit === "bytes") return formatBytes(value);
  if (unit === "percent") return `${Number(value.toFixed(1))}%`;
  if (unit === "records") return `${value.toLocaleString("en-US")} records`;
  if (unit === "days") return `${Number(value.toFixed(1))} ${value === 1 ? "day" : "days"}`;
  return String(value);
}

/** The channels a rule can use; the others only get usage reports. */
function alertChannels(data: AlertsResponse) {
  return data.notifications.filter((channel) => channel.takesAlerts);
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function factorOf(unit: ScaledUnit, index: number): number {
  return UNITS[unit][index]?.factor ?? 1;
}

/** The largest unit that shows the value as a whole number. */
function bestUnit(value: number, unit: ScaledUnit): number {
  for (let i = UNITS[unit].length - 1; i > 0; i--) {
    if (value > 0 && value % factorOf(unit, i) === 0) return i;
  }
  return 0;
}

/** A number with a unit to choose; value and onChange use seconds or bytes. */
function UnitInput({ id, value, onChange, unit, min }: {
  id?: string;
  value?: number;
  onChange?: (value: number | null) => void;
  unit: ScaledUnit;
  min: number;
}) {
  const [index, setIndex] = useState(() => bestUnit(value ?? 0, unit));
  const shown = value === undefined || value === null ? null : value / factorOf(unit, index);
  return (
    <Space.Compact style={{ width: "100%" }}>
      <InputNumber
        id={id}
        min={min}
        value={shown}
        style={{ width: "100%" }}
        onChange={(next) => onChange?.(next === null ? null : Math.round(next * factorOf(unit, index)))}
      />
      <Select
        aria-label="Unit"
        value={index}
        style={{ width: 120 }}
        options={UNITS[unit].map((item, i) => ({ value: i, label: item.label }))}
        onChange={(next) => {
          setIndex(next);
          if (shown !== null) onChange?.(Math.round(shown * factorOf(unit, next)));
        }}
      />
    </Space.Compact>
  );
}

function useDebounced<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = window.setTimeout(() => setDebounced(value), delayMs);
    return () => window.clearTimeout(timer);
  }, [value, delayMs]);
  return debounced;
}

function RulePreview({ condition, threshold, unit, forSeconds }: {
  condition: string;
  threshold: number;
  unit: string;
  forSeconds: number;
}) {
  const key = useDebounced(`${condition}|${threshold}`, 400);
  const { data, error, loading } = useApi(
    (signal) => {
      const [name = "", value] = key.split("|");
      return previewAlertRule(name, Number(value), { signal });
    },
    [key],
    15000,
  );
  if (loading) return <Alert type="info" message="Checking the latest data…" />;
  if (error) return <Alert type="error" showIcon message="No preview" description={error.message} />;
  if (!data) return null;
  if (data.unavailable) return <Alert type="info" showIcon message="No preview" description={data.unavailable} />;
  const wait = forSeconds > 0 ? ` once this has lasted ${formatDuration(forSeconds)}` : " at the next check";
  return (
    <Alert
      type={data.total > 0 ? "warning" : "success"}
      showIcon
      message={
        data.total > 0
          ? `Would raise ${data.total} ${data.total === 1 ? "alert" : "alerts"}${wait}`
          : "Nothing would fire right now"
      }
      description={
        <>
          {unit && (
            <div>
              Highest value now:{" "}
              {data.highest ? (
                <><Text strong>{formatRuleValue(data.highest.value, unit)}</Text> ({data.highest.target})</>
              ) : "nothing above 0"}
            </div>
          )}
          {data.matches.length > 0 && (
            <ul style={{ margin: "8px 0 0", paddingLeft: 18 }}>
              {data.matches.map((item) => <li key={item.title + item.target}>{item.title}</li>)}
              {data.total > data.matches.length && <li>and {data.total - data.matches.length} more</li>}
            </ul>
          )}
          {data.evaluatedAt && (
            <Text type="secondary" style={{ fontSize: 12 }}>Data of {new Date(data.evaluatedAt).toLocaleTimeString()}</Text>
          )}
        </>
      }
    />
  );
}

/** A rule form that is open. version is the one the user has seen. */
interface Editing {
  rule: AlertRuleInput;
  version: number;
}

function RuleDrawer({ editing, data, activeAlerts, onClose, refresh }: {
  editing: Editing;
  data: AlertsResponse;
  activeAlerts: number;
  onClose: () => void;
  refresh: () => void;
}) {
  const [form] = Form.useForm<AlertRuleInput>();
  const nameRef = useRef<InputRef>(null);
  const [version, setVersion] = useState(editing.version);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const condition = Form.useWatch("condition", form) ?? editing.rule.condition;
  const threshold = Form.useWatch("threshold", form) ?? editing.rule.threshold;
  const forSeconds = Form.useWatch("forSeconds", form) ?? editing.rule.forSeconds;
  const severity = Form.useWatch("severity", form) ?? editing.rule.severity;
  const channels = Form.useWatch("channels", form) ?? editing.rule.channels;
  // Every condition is also a rule of the config file.
  const conditions = data.rules.filter((rule) => rule.source === "file");
  const base = conditions.find((rule) => rule.id === condition);
  const unit = base?.thresholdUnit ?? "";
  const criticalOnly = data.notifications
    .filter((channel) => channel.minSeverity === "critical" && channels.includes(channel.name))
    .map((channel) => channel.name);

  const save = async (values: AlertRuleInput) => {
    setSaving(true);
    setError(null);
    try {
      await saveAlertRule(version, {
        ...values,
        id: editing.rule.id,
        threshold: unit ? values.threshold : 0,
        forSeconds: values.forSeconds ?? 0,
      });
      message.success("Rule saved");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setSaving(false);
      refresh();
    }
  };

  return (
    <Drawer
      open
      width={520}
      title={editing.rule.id ? "Edit alert rule" : "New alert rule"}
      onClose={onClose}
      maskClosable={false}
      afterOpenChange={(open) => { if (open) nameRef.current?.focus(); }}
      footer={
        <Space>
          <Button type="primary" loading={saving} onClick={() => form.submit()}>Save</Button>
          <Button onClick={onClose}>Cancel</Button>
        </Space>
      }
    >
      <Form form={form} layout="vertical" initialValues={editing.rule} onFinish={(values) => void save(values)}>
        {error && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 16 }}
            message="Not saved"
            description={error.message}
            action={
              error instanceof ApiError && error.status === 409 && data.rulesVersion !== version ? (
                <Button size="small" onClick={() => { setVersion(data.rulesVersion); setError(null); }}>
                  Keep my input
                </Button>
              ) : undefined
            }
          />
        )}
        {activeAlerts > 0 && (
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 16 }}
            message={`This rule has ${activeAlerts} active ${activeAlerts === 1 ? "alert" : "alerts"}`}
            description="An alert that no longer matches the rule ends as closed, not as resolved."
          />
        )}
        <Form.Item name="name" label="Name" rules={[{ required: true, whitespace: true, message: "Enter a name" }]}>
          <Input maxLength={80} ref={nameRef} />
        </Form.Item>
        <Form.Item name="condition" label="Condition" extra={base?.description} rules={[{ required: true }]}>
          <Select
            showSearch
            optionFilterProp="label"
            options={conditions.map((rule) => ({ value: rule.id, label: rule.name }))}
            onChange={(id: string) => {
              // The old number means nothing in the new unit.
              const next = conditions.find((rule) => rule.id === id);
              if (next) form.setFieldsValue({ threshold: next.threshold, forSeconds: next.forSeconds });
            }}
          />
        </Form.Item>
        {unit === "percent" && (
          <Form.Item name="threshold" label="At or above" rules={[{ required: true, message: "Enter a threshold" }]}>
            <InputNumber min={0.1} max={100} addonAfter="%" style={{ width: "100%" }} />
          </Form.Item>
        )}
        {(unit === "records" || unit === "days") && (
          <Form.Item name="threshold" label="At or above" rules={[{ required: true, message: "Enter a threshold" }]}>
            <InputNumber min={1} precision={0} addonAfter={unit} style={{ width: "100%" }} />
          </Form.Item>
        )}
        {(unit === "seconds" || unit === "bytes") && (
          <Form.Item name="threshold" label="At or above" rules={[{ required: true, message: "Enter a threshold" }]}>
            <UnitInput key={condition} unit={unit} min={1} />
          </Form.Item>
        )}
        <Form.Item name="forSeconds" label="Fire after it has lasted" extra="0 fires at the first check that finds it.">
          <UnitInput key={condition} unit="seconds" min={0} />
        </Form.Item>
        {(!unit || threshold > 0) && (
          <div style={{ marginBottom: 24 }}>
            <RulePreview condition={condition} threshold={unit ? threshold : 0} unit={unit} forSeconds={forSeconds ?? 0} />
          </div>
        )}
        <Form.Item name="severity" label="Severity">
          <Radio.Group
            optionType="button"
            options={[{ value: "warning", label: "Warning" }, { value: "critical", label: "Critical" }]}
          />
        </Form.Item>
        <Form.Item
          name="channels"
          label="Notification channels"
          extra={
            data.notifications.length === 0
              ? "No channel is configured. Alerts are shown on this page only."
              : "Without a channel, alerts are shown on this page only. Channels are set up in the config file."
          }
        >
          <Select
            mode="multiple"
            allowClear
            placeholder="None"
            options={alertChannels(data).map((channel) => ({ value: channel.name, label: `${channel.name} (${channel.type})` }))}
          />
        </Form.Item>
        {severity === "warning" && criticalOnly.length > 0 && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 16 }}
            message={`${criticalOnly.join(", ")} takes critical alerts only and will not get this one`}
          />
        )}
        <Form.Item name="enabled" label="Enabled" valuePropName="checked">
          <Switch />
        </Form.Item>
      </Form>
    </Drawer>
  );
}

function inputOf(rule: AlertRuleView): AlertRuleInput {
  return {
    id: rule.id,
    name: rule.name,
    condition: rule.condition,
    enabled: rule.enabled,
    severity: rule.severity,
    threshold: rule.threshold,
    forSeconds: rule.forSeconds,
    channels: rule.channels,
  };
}

/** "Rule (copy)", "Rule (copy 2)", … within the 80 characters of a name. */
export function copyName(name: string, taken: string[]): string {
  const used = new Set(taken.map((item) => item.toLowerCase()));
  for (let i = 1; ; i++) {
    const suffix = i === 1 ? " (copy)" : ` (copy ${i})`;
    const candidate = name.slice(0, 80 - suffix.length) + suffix;
    if (!used.has(candidate.toLowerCase())) return candidate;
  }
}

export default function AlertRulesTab({ data, refresh }: { data: AlertsResponse; refresh: () => void }) {
  const canAdmin = useCan("admin");
  const [editing, setEditing] = useState<Editing | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const editable = canAdmin && !data.rulesReadOnly;
  const why = canAdmin ? data.rulesReadOnly : "Admin role required";
  const version = data.rulesVersion;
  const activeOf = (id: string) => data.active.filter((alert) => alert.ruleId === id).length;
  const known = new Set(alertChannels(data).map((channel) => channel.name));

  const change = async (id: string, action: () => Promise<unknown>, done: string) => {
    setBusy(id);
    try {
      await action();
      message.success(done);
    } catch (err) {
      message.error(errorText(err));
    } finally {
      setBusy(null);
      refresh();
    }
  };

  const open = (rule: AlertRuleInput) =>
    setEditing({ version, rule: { ...rule, channels: rule.channels.filter((name) => known.has(name)) } });

  const create = () => {
    const base = data.rules.find((rule) => rule.id === "host_cpu_high");
    open({
      name: "",
      condition: "host_cpu_high",
      enabled: true,
      severity: "warning",
      threshold: base?.threshold ?? 90,
      forSeconds: base?.forSeconds ?? 60,
      channels: alertChannels(data).filter((channel) => channel.minSeverity !== "critical").map((channel) => channel.name),
    });
  };

  const closing = (rule: AlertRuleView) => {
    const count = activeOf(rule.id);
    return count > 0
      ? `Its ${count} active ${count === 1 ? "alert ends" : "alerts end"} now as closed. Channels that got them receive a "closed" message, not "resolved".`
      : "It has no active alert.";
  };

  const toggle = (rule: AlertRuleView, enabled: boolean) => {
    const run = () =>
      change(rule.id, () => saveAlertRule(version, { ...inputOf(rule), channels: rule.channels.filter((name) => known.has(name)), enabled }), enabled ? "Rule enabled" : "Rule disabled");
    if (enabled || activeOf(rule.id) === 0) {
      void run();
      return;
    }
    Modal.confirm({ title: `Disable "${rule.name}"?`, content: closing(rule), okText: "Disable", onOk: run });
  };

  const columns = [
    {
      title: "Rule",
      key: "name",
      render: (_: unknown, rule: AlertRuleView) => (
        <div>
          <Space size={6} wrap>
            <Text strong>{rule.name}</Text>
            {rule.mutedUntil && (
              <Tooltip title={`No notifications until ${new Date(rule.mutedUntil).toLocaleString()}${rule.mutedBy ? `, muted by ${rule.mutedBy}` : ""}`}>
                <Tag color="blue">muted</Tag>
              </Tooltip>
            )}
            {activeOf(rule.id) > 0 && <Tag color="red">{activeOf(rule.id)} active</Tag>}
          </Space>
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: 0 }} ellipsis={{ rows: 2, tooltip: rule.description }}>
            {rule.description}
          </Typography.Paragraph>
        </div>
      ),
    },
    {
      title: "Source",
      dataIndex: "source",
      key: "source",
      width: 120,
      filters: [{ text: "Config file", value: "file" }, { text: "Created here", value: "ui" }],
      onFilter: (value: unknown, rule: AlertRuleView) => rule.source === value,
      render: (_: unknown, rule: AlertRuleView) => rule.source === "file" ? (
        <Tooltip title="Set in cloudberry-command-center.yaml or by default. Change it there and restart, or copy it.">Config file</Tooltip>
      ) : (
        <Tooltip title={rule.updatedAt && `Changed ${new Date(rule.updatedAt).toLocaleString()}${rule.updatedBy ? ` by ${rule.updatedBy}` : ""}`}>
          Created here
        </Tooltip>
      ),
    },
    {
      title: "Severity",
      dataIndex: "severity",
      key: "severity",
      width: 90,
      render: (value: string) => <Tag color={value === "critical" ? "red" : "orange"}>{value}</Tag>,
    },
    {
      title: "Threshold",
      key: "threshold",
      width: 110,
      render: (_: unknown, rule: AlertRuleView) => (
        <span className="mono">{rule.thresholdUnit ? `≥ ${formatRuleValue(rule.threshold, rule.thresholdUnit)}` : "—"}</span>
      ),
    },
    {
      title: "Must last",
      dataIndex: "forSeconds",
      key: "forSeconds",
      width: 90,
      render: (value: number) => <span className="mono">{value > 0 ? formatDuration(value) : "no delay"}</span>,
    },
    {
      title: "Channels",
      dataIndex: "channels",
      key: "channels",
      width: 150,
      render: (names: string[]) => names.length === 0 ? <Text type="secondary">this page only</Text> : (
        <Space size={4} wrap>
          {names.map((name) => known.has(name) ? <Tag key={name}>{name}</Tag> : (
            <Tooltip key={name} title="This channel is no longer configured and gets nothing">
              <Tag color="red">{name}: missing</Tag>
            </Tooltip>
          ))}
        </Space>
      ),
    },
    {
      title: "Enabled",
      key: "enabled",
      width: 80,
      render: (_: unknown, rule: AlertRuleView) => rule.source === "file" ? (
        <Tag color={rule.enabled ? "green" : "default"}>{rule.enabled ? "Yes" : "No"}</Tag>
      ) : (
        <Tooltip title={why}>
          <Switch
            size="small"
            aria-label={`Enable ${rule.name}`}
            checked={rule.enabled}
            disabled={!editable}
            loading={busy === rule.id}
            onChange={(enabled) => toggle(rule, enabled)}
          />
        </Tooltip>
      ),
    },
    ...(canAdmin ? [{
      title: "",
      key: "actions",
      width: 190,
      render: (_: unknown, rule: AlertRuleView) => (
        <Space size={4}>
          <Dropdown
            disabled={!editable || busy === rule.id}
            trigger={["click"]}
            menu={{
              items: [
                ...MUTE_CHOICES.map((choice) => ({ key: String(choice.minutes), label: `Mute for ${choice.label}` })),
                ...(rule.mutedUntil ? [{ key: "0", label: "End the mute" }] : []),
              ],
              onClick: ({ key }) => void change(
                rule.id,
                () => muteAlertRule(version, rule.id, Number(key)),
                key === "0" ? "Mute ended" : "Rule muted. Its alerts are still shown here.",
              ),
            }}
          >
            <Button size="small">Mute</Button>
          </Dropdown>
          {rule.source === "ui" && (
            <Tooltip title="Edit">
              <Button size="small" icon={<EditOutlined />} aria-label={`Edit ${rule.name}`} disabled={!editable} onClick={() => open(inputOf(rule))} />
            </Tooltip>
          )}
          <Tooltip title="Copy">
            <Button
              size="small"
              icon={<CopyOutlined />}
              aria-label={`Copy ${rule.name}`}
              disabled={!editable}
              onClick={() => open({ ...inputOf(rule), id: undefined, name: copyName(rule.name, data.rules.map((item) => item.name)) })}
            />
          </Tooltip>
          {rule.source === "ui" && (
            <Tooltip title="Delete">
              <Button
                size="small"
                danger
                icon={<DeleteOutlined />}
                aria-label={`Delete ${rule.name}`}
                disabled={!editable}
                onClick={() => Modal.confirm({
                  title: `Delete "${rule.name}"?`,
                  content: closing(rule),
                  okText: "Delete",
                  okType: "danger",
                  onOk: () => change(rule.id, () => deleteAlertRule(version, rule.id), "Rule deleted"),
                })}
              />
            </Tooltip>
          )}
        </Space>
      ),
    }] : []),
  ];

  // The rules made here come first: they are the ones that can be changed.
  const rows = [...data.rules.filter((rule) => rule.source === "ui"), ...data.rules.filter((rule) => rule.source === "file")];

  return (
    <>
      <Space wrap style={{ marginBottom: 12 }}>
        <Tooltip title={why}>
          <Button type="primary" icon={<PlusOutlined />} disabled={!editable} onClick={create}>New rule</Button>
        </Tooltip>
        <Text type="secondary">
          Rules from the config file are read-only here. Copy one to use other limits, and set enabled: false for the original in the file.
        </Text>
      </Space>
      {canAdmin && data.rulesReadOnly && (
        <Alert type="info" showIcon style={{ marginBottom: 12 }} message="Rules cannot be edited here" description={`To allow it, ${data.rulesReadOnly}.`} />
      )}
      <Table size="small" dataSource={rows} rowKey="id" pagination={false} scroll={{ x: 1100 }} columns={columns} />
      {editing && (
        <RuleDrawer
          editing={editing}
          data={data}
          activeAlerts={editing.rule.id ? activeOf(editing.rule.id) : 0}
          onClose={() => setEditing(null)}
          refresh={refresh}
        />
      )}
    </>
  );
}
