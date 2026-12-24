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
import {
  Alert, Button, Card, Drawer, Empty, Form, Input, InputNumber, Modal, Select, Space, Spin, Switch, Table, Tag, Tooltip, Typography, message,
} from "antd";
import { DeleteOutlined, EditOutlined, PlusOutlined } from "@ant-design/icons";
import { useSearchParams } from "react-router-dom";
import {
  ApiError, deleteProbe, getDatabases, getProbeHistory, getProbes, saveProbe,
  type ProbeInput, type ProbeResult, type ProbesResponse, type ProbeView,
} from "../api";
import ErrorAlert from "../components/ErrorAlert";
import { MetricLineChart } from "../components/MetricTrendCharts";
import TimeRangeSelector from "../components/TimeRangeSelector";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { formatElapsed, historySummary, NEW_PROBE, probeInput, probeState, runSummary, type ProbeState } from "../probes";
import { maxGapMs, trendRequestWindow } from "../trends";

const { Text, Paragraph } = Typography;

const POLL_MS = 10_000;

const STATES: Record<ProbeState, { label: string; color?: string; hint?: string }> = {
  ok: { label: "OK", color: "success" },
  failed: { label: "Failed", color: "error" },
  skipped: { label: "Not run", color: "warning", hint: "The coordinator does not accept connections" },
  waiting: { label: "Waiting", hint: "No run has finished yet" },
  off: { label: "Disabled" },
  blocked: { label: "Not running", hint: "Own SQL is off in the configuration" },
};

function StateTag({ state }: { state: ProbeState }) {
  const { label, color, hint } = STATES[state];
  return <Tooltip title={hint}><Tag color={color}>{label}</Tag></Tooltip>;
}

/** One bar per run. A failed run is a full bar, higher than any other, and the text counts it. */
function RunBars({ results }: { results: ProbeResult[] }) {
  if (results.length === 0) return <Text type="secondary">No runs yet</Text>;
  const width = 150;
  const height = 24;
  const slot = width / 60;
  const highest = Math.max(...results.map((result) => result.elapsedMs ?? 0), 1);
  return (
    <div style={{ lineHeight: 1.2 }}>
      <svg width={width} height={height} role="img" aria-label={`Latest runs: ${runSummary(results)}`}>
        {results.map((result, index) => {
          const x = index * slot;
          if (result.status === "skipped") {
            return <line key={result.time} x1={x} x2={x + slot - 1} y1={height - 1} y2={height - 1} stroke="var(--cc-text-secondary)" strokeWidth={2} />;
          }
          const failed = result.status === "failed";
          const size = failed ? height : Math.max(2, ((result.elapsedMs ?? 0) / highest) * (height - 6));
          return <rect key={result.time} x={x} y={height - size} width={slot - 1} height={size} fill={failed ? "var(--cc-red)" : "var(--cc-green)"} />;
        })}
      </svg>
      <div><Text type="secondary" style={{ fontSize: 12 }}>{runSummary(results)}</Text></div>
    </div>
  );
}

function ProbeDetails({ probe }: { probe: ProbeView }) {
  const { range } = useTimeRange();
  const { from, to } = trendRequestWindow(range);
  const { data, error, loading } = useApi((signal) => getProbeHistory({ id: probe.id, from, to }, { signal }), [probe.id, from, to]);
  const summary = data ? historySummary(data) : null;
  const averages = data?.points.map((point) => point.averageMs) ?? [];
  const peaks = data?.source === "clickhouse" ? data.points.map((point) => point.maxMs) : averages.map(() => null);
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <div>
        <Text type="secondary">
          Every {formatDuration(probe.intervalSeconds)}, timeout {formatDuration(probe.timeoutSeconds)}
          {probe.database && <>, database <code>{probe.database}</code></>}
        </Text>
        <pre style={{ margin: "8px 0 0", maxHeight: 200, overflow: "auto", whiteSpace: "pre-wrap" }}>{probe.sql}</pre>
      </div>
      <TimeRangeSelector />
      <ErrorAlert error={error} />
      {loading && <Spin />}
      {data?.note && <Alert type="info" showIcon message="No long-term history" description={data.note} />}
      {data && summary && (summary.runs === 0 ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="No runs in this time range" />
      ) : (
        <>
          <Text>
            {summary.runs.toLocaleString()} {summary.runs === 1 ? "run" : "runs"}, {summary.failed.toLocaleString()} failed
            {summary.skipped > 0 && <>, {summary.skipped.toLocaleString()} not run while the coordinator was down</>}. Longest: {formatElapsed(summary.maxMs)}.
          </Text>
          <MetricLineChart
            chart={{
              title: "Response time (ms)",
              hint: "Runs without an answer are gaps. The dashed line is the longest run of each step.",
              mode: "number",
              series: [{ name: "average", values: averages, peaks }],
            }}
            times={data.points.map((point) => Date.parse(point.time))}
            axis={{ from: Date.parse(from), to: Date.parse(to) }}
            gapMs={maxGapMs(data.stepSeconds || probe.intervalSeconds)}
          />
          <Table
            size="small"
            rowKey="time"
            title={() => "Latest failed runs"}
            dataSource={data.failures}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            locale={{ emptyText: "No failed runs in this time range" }}
            columns={[
              { title: "Time", dataIndex: "time", width: 180, render: (time: string) => new Date(time).toLocaleString() },
              { title: "Error", dataIndex: "error" },
            ]}
          />
        </>
      ))}
    </Space>
  );
}

/** A probe form that is open. version is the one the user has seen. */
interface Editing {
  probe: ProbeInput;
  version: number;
}

function ProbeForm({ editing, current, onClose, refresh }: {
  editing: Editing;
  current: ProbesResponse;
  onClose: () => void;
  refresh: () => void;
}) {
  const [form] = Form.useForm<ProbeInput>();
  const [version, setVersion] = useState(editing.version);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const databases = useApi((signal) => getDatabases({ signal }), []);

  const save = async (values: ProbeInput) => {
    setSaving(true);
    setError(null);
    try {
      await saveProbe(version, { ...values, id: editing.probe.id, slowSeconds: values.slowSeconds ?? 0 });
      message.success("Probe saved");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setSaving(false);
      refresh();
    }
  };

  const changed = error instanceof ApiError && error.status === 409 && current.version !== version;
  return (
    <Drawer
      open
      width={560}
      title={editing.probe.id ? "Edit probe" : "New probe"}
      onClose={onClose}
      maskClosable={false}
      footer={
        <Space>
          <Button type="primary" loading={saving} onClick={() => form.submit()}>Save</Button>
          <Button onClick={onClose}>Cancel</Button>
        </Space>
      }
    >
      <Form form={form} layout="vertical" initialValues={editing.probe} onFinish={(values) => void save(values)}>
        {error && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 16 }}
            message="Not saved"
            description={error.message}
            action={changed && (
              <Button size="small" onClick={() => { setVersion(current.version); setError(null); }}>Keep my input</Button>
            )}
          />
        )}
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="The SQL runs as the service account of Command Center"
          description="It runs in a read-only transaction. That does not stop functions with side effects, such as pg_terminate_backend. Every user who can open this page sees the SQL and its errors."
        />
        <Form.Item name="name" label="Name" rules={[{ required: true, whitespace: true, message: "Enter a name" }]}>
          <Input maxLength={80} autoFocus />
        </Form.Item>
        <Form.Item
          name="database"
          label="Database"
          rules={[{ required: true, message: "Choose a database" }]}
          extra={databases.error ? `The databases could not be read: ${databases.error.message}` : undefined}
        >
          <Select showSearch loading={databases.loading} options={(databases.data?.databases ?? []).map((name) => ({ value: name, label: name }))} />
        </Form.Item>
        <Form.Item
          name="sql"
          label="SQL"
          rules={[{ required: true, whitespace: true, message: "Enter a query" }]}
          extra="One SELECT, WITH, VALUES or TABLE statement. The run ends after 1,000 rows, and no row is kept."
        >
          <Input.TextArea autoSize={{ minRows: 4, maxRows: 16 }} maxLength={10_000} spellCheck={false} style={{ fontFamily: "monospace" }} />
        </Form.Item>
        <Space size={16} align="start" wrap>
          <Form.Item name="intervalSeconds" label="Run every" rules={[{ required: true, message: "Enter an interval" }]}>
            <InputNumber min={30} max={86_400} precision={0} addonAfter="seconds" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item
            name="timeoutSeconds"
            label="Timeout"
            dependencies={["intervalSeconds"]}
            rules={[
              { required: true, message: "Enter a timeout" },
              ({ getFieldValue }) => ({
                validator: (_, value?: number) => value && value >= Number(getFieldValue("intervalSeconds"))
                  ? Promise.reject(new Error("Must be shorter than the interval")) : Promise.resolve(),
              }),
            ]}
          >
            <InputNumber min={1} max={300} precision={0} addonAfter="seconds" style={{ width: 200 }} />
          </Form.Item>
        </Space>
        <Form.Item
          name="slowSeconds"
          label="Slow from"
          extra="Raises the alert “Probe query slow”. With 0, the limit of the alert rule counts."
          dependencies={["timeoutSeconds"]}
          rules={[({ getFieldValue }) => ({
            validator: (_, value?: number) => value && value > Number(getFieldValue("timeoutSeconds"))
              ? Promise.reject(new Error("Must not be longer than the timeout")) : Promise.resolve(),
          })]}
        >
          <InputNumber min={0} max={300} step={0.5} addonAfter="seconds" style={{ width: 200 }} />
        </Form.Item>
        <Form.Item name="enabled" label="Enabled" valuePropName="checked">
          <Switch />
        </Form.Item>
      </Form>
    </Drawer>
  );
}

export default function ProbesTab() {
  const canAdmin = useCan("admin");
  const [params, setParams] = useSearchParams();
  const { data, error, loading, refresh } = useApi((signal) => getProbes({ signal }), [], POLL_MS);
  const [editing, setEditing] = useState<Editing | null>(null);

  const openId = params.get("probe");
  const show = (id: string | null) => {
    const next = new URLSearchParams(params);
    if (id) {
      next.set("tab", "probes");
      next.set("probe", id);
    } else {
      next.delete("probe");
    }
    setParams(next, { replace: true });
  };

  if (loading) return <Spin />;
  if (!data) return <ErrorAlert error={error} />;
  if (!data.enabled) {
    return <Alert type="info" showIcon message="Probe queries are off" description="Set probes.enabled in the configuration to let Command Center check the database regularly." />;
  }

  const editable = canAdmin && !data.readOnly;
  const why = canAdmin ? data.readOnly : "Admin role required";
  const shown = data.probes.find((probe) => probe.id === openId);

  const remove = (probe: ProbeView) => {
    Modal.confirm({
      title: `Delete the probe “${probe.name}”?`,
      content: "It does not run any more. This cannot be undone.",
      okText: "Delete",
      okType: "danger",
      onOk: async () => {
        try {
          await deleteProbe(data.version, probe.id);
          message.success("Probe deleted");
        } catch (err) {
          message.error(err instanceof Error ? err.message : String(err));
        } finally {
          refresh();
        }
      },
    });
  };

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      {data.coordinatorDown && (
        <Alert
          type="error"
          showIcon
          message="The coordinator does not accept connections"
          description="Only the Connect probe goes on, to find out when it is back."
        />
      )}
      <Card
        size="small"
        title="Probe queries"
        extra={
          <Tooltip title={why}>
            <Button type="primary" icon={<PlusOutlined />} disabled={!editable} onClick={() => setEditing({ probe: NEW_PROBE, version: data.version })}>
              New probe
            </Button>
          </Tooltip>
        }
      >
        <Paragraph type="secondary">
          Small queries that Command Center runs regularly to see whether the database answers and how fast. Choose a name for the history.
        </Paragraph>
        <Table
          size="small"
          rowKey="id"
          pagination={false}
          dataSource={data.probes}
          scroll={{ x: 1000 }}
          columns={[
            {
              title: "Name",
              key: "name",
              width: 150,
              render: (_, probe) => (
                <Button type="link" size="small" style={{ padding: 0, height: "auto", whiteSpace: "normal", textAlign: "left" }} onClick={() => show(probe.id)}>
                  {probe.name}
                </Button>
              ),
            },
            {
              title: "Source",
              key: "source",
              width: 105,
              render: (_, probe) => probe.source === "built-in" ? "Built-in" : (
                <Tooltip title={probe.updatedAt && `Changed by ${probe.updatedBy || "unknown"}, ${new Date(probe.updatedAt).toLocaleString()}`}>Created here</Tooltip>
              ),
            },
            { title: "Status", key: "status", width: 90, render: (_, probe) => <StateTag state={probeState(probe, data.customSql)} /> },
            {
              title: "Last run",
              key: "last",
              render: (_, probe) => {
                const last = probe.recent[probe.recent.length - 1];
                if (!last) return "—";
                return (
                  <>
                    <div>{new Date(last.time).toLocaleTimeString()}</div>
                    {last.error && <Text type={last.status === "failed" ? "danger" : "secondary"}>{last.error}</Text>}
                  </>
                );
              },
            },
            {
              title: "Response time",
              key: "elapsed",
              width: 120,
              align: "right",
              render: (_, probe) => formatElapsed(probe.recent[probe.recent.length - 1]?.elapsedMs),
            },
            { title: "Latest runs", key: "runs", width: 170, render: (_, probe) => <RunBars results={probe.recent} /> },
            { title: "Every", key: "interval", width: 70, align: "right", render: (_, probe) => formatDuration(probe.intervalSeconds) },
            {
              title: "Actions",
              key: "actions",
              width: 90,
              render: (_, probe) => probe.source === "ui" && (
                <Tooltip title={why}>
                  <Space>
                    <Button
                      size="small" aria-label={`Edit ${probe.name}`} icon={<EditOutlined />} disabled={!editable}
                      onClick={() => setEditing({ probe: probeInput(probe), version: data.version })}
                    />
                    <Button size="small" danger aria-label={`Delete ${probe.name}`} icon={<DeleteOutlined />} disabled={!editable} onClick={() => remove(probe)} />
                  </Space>
                </Tooltip>
              ),
            },
          ]}
        />
        {canAdmin && data.readOnly && (
          <Text type="secondary" style={{ display: "block", marginTop: 12 }}>Probes cannot be added or changed: {data.readOnly}.</Text>
        )}
      </Card>
      {shown && (
        <Drawer open width={760} title={shown.name} onClose={() => show(null)}>
          <ProbeDetails probe={shown} />
        </Drawer>
      )}
      {editing && <ProbeForm editing={editing} current={data} onClose={() => setEditing(null)} refresh={refresh} />}
    </Space>
  );
}
