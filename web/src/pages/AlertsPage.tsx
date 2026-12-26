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
import { Link, useSearchParams } from "react-router-dom";
import { Alert, Button, Card, Modal, Space, Table, Tabs, Tag, Tooltip, Typography, message } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import {
  ackAlert,
  getAlerts,
  testNotification,
  type AlertItem,
  type NotificationChannelStatus,
} from "../api/client";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import ErrorAlert from "../components/ErrorAlert";
import { formatDuration as formatDurationShared } from "../format";
import { useCan } from "../hooks/useCan";
import AlertRulesTab from "./AlertRulesTab";

const { Title, Text } = Typography;

/** Where to repair what an alert is about. */
const REPAIR: Record<string, { to: string; label: string }> = {
  segment_down: { to: "/cluster?tab=recovery", label: "Recover the segment →" },
  mirror_not_in_sync: { to: "/cluster?tab=recovery", label: "Show recovery →" },
  replication_lag: { to: "/cluster?tab=replication", label: "Show replication →" },
  cluster_unbalanced: { to: "/cluster?tab=recovery", label: "Rebalance the cluster →" },
};

function severityColor(severity: string): string {
  return severity === "critical" ? "red" : "orange";
}

function formatTime(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "immediate";
  return formatDurationShared(seconds);
}

function Stat({ label, value, color }: { label: string; value: number; color?: string }) {
  return (
    <Card size="small" styles={{ body: { padding: "12px 16px" } }}>
      <Text type="secondary" style={{ fontSize: 12 }}>{label}</Text>
      <div style={{ fontSize: 26, fontWeight: 700, color }}>{value}</div>
    </Card>
  );
}

export default function AlertsPage() {
  const canOperate = useCan("operate");
  const canAdmin = useCan("admin");
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getAlerts({ signal }), []);
  useLiveRefresh(refresh);
  const [params, setParams] = useSearchParams();
  const [acking, setAcking] = useState<string | null>(null);
  const [testing, setTesting] = useState<string | null>(null);

  const sendTest = async (channel: string) => {
    setTesting(channel);
    try {
      await testNotification(channel);
      message.success(`Test notification sent to ${channel}`);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setTesting(null);
      refresh();
    }
  };

  const acknowledge = (alert: AlertItem) => {
    Modal.confirm({
      title: "Acknowledge alert",
      content: alert.title,
      okText: "Acknowledge",
      onOk: async () => {
        setAcking(alert.id);
        try {
          await ackAlert(alert.id);
          message.success("Alert acknowledged");
          refresh();
        } catch (err) {
          message.error(`Failed to acknowledge: ${err instanceof Error ? err.message : String(err)}`);
        } finally {
          setAcking(null);
        }
      },
    });
  };

  const activeColumns = [
    {
      title: "Severity",
      dataIndex: "severity",
      key: "severity",
      width: 100,
      render: (value: string) => <Tag color={severityColor(value)}>{value}</Tag>,
    },
    {
      title: "Alert",
      dataIndex: "title",
      key: "title",
      render: (value: string, record: AlertItem) => (
        <div>
          <Text strong>{value}</Text>
          {record.detail && <div><Text type="secondary" style={{ fontSize: 12 }}>{record.detail}</Text></div>}
          {REPAIR[record.ruleId] && <div><Link to={REPAIR[record.ruleId]!.to}>{REPAIR[record.ruleId]!.label}</Link></div>}
          {record.queryText && <div><Text type="secondary" className="mono" style={{ fontSize: 12 }}>{record.queryText}</Text></div>}
        </div>
      ),
    },
    {
      title: "Rule",
      dataIndex: "ruleName",
      key: "ruleId",
      width: 190,
      render: (value: string, record: AlertItem) => <Tooltip title={record.ruleId}>{value || record.ruleId}</Tooltip>,
    },
    { title: "Target", dataIndex: "target", key: "target", width: 230 },
    {
      title: "Fired at",
      dataIndex: "firedAt",
      key: "firedAt",
      width: 180,
      render: (value: string) => <span className="mono" style={{ fontSize: 12 }}>{formatTime(value)}</span>,
    },
    {
      title: "Acknowledged",
      key: "acknowledged",
      width: 220,
      render: (_: unknown, record: AlertItem) => record.acknowledgedAt ? (
        <Text type="secondary" style={{ fontSize: 12 }}>
          {record.acknowledgedBy} · {formatTime(record.acknowledgedAt)}
        </Text>
      ) : (
        <Tooltip title={canOperate ? undefined : "Operator or admin role required"}>
          <Button
            size="small"
            disabled={!canOperate}
            loading={acking === record.id}
            onClick={() => acknowledge(record)}
          >
            Acknowledge
          </Button>
        </Tooltip>
      ),
    },
  ];

  const historyColumns = [
    {
      title: "Severity",
      dataIndex: "severity",
      key: "severity",
      width: 100,
      render: (value: string) => <Tag color={severityColor(value)}>{value}</Tag>,
    },
    {
      title: "Alert",
      dataIndex: "title",
      key: "title",
      render: (value: string, record: AlertItem) => (
        <div>
          <Text strong>{value}</Text>
          <div><Text type="secondary" style={{ fontSize: 12 }}>{record.ruleName || record.ruleId} · {record.target}</Text></div>
        </div>
      ),
    },
    {
      title: "Fired at",
      dataIndex: "firedAt",
      key: "firedAt",
      width: 180,
      render: (value: string) => <span className="mono" style={{ fontSize: 12 }}>{formatTime(value)}</span>,
    },
    {
      title: "Ended at",
      dataIndex: "resolvedAt",
      key: "resolvedAt",
      width: 200,
      render: (value: string | undefined, record: AlertItem) => (
        <div>
          <span className="mono" style={{ fontSize: 12 }}>{formatTime(value)}</span>
          <div>
            {record.closeReason ? (
              <Tooltip title="The rule was changed while the alert was active. The condition may still hold.">
                <Tag>closed: {record.closeReason}</Tag>
              </Tooltip>
            ) : (
              <Text type="secondary" style={{ fontSize: 12 }}>resolved</Text>
            )}
          </div>
        </div>
      ),
    },
    {
      title: "Acknowledged by",
      key: "acknowledged",
      width: 220,
      render: (_: unknown, record: AlertItem) => record.acknowledgedBy || "—",
    },
  ];

  const channelColumns = [
    { title: "Channel", dataIndex: "name", key: "name", width: 180 },
    {
      title: "Type",
      dataIndex: "type",
      key: "type",
      width: 100,
      render: (value: string) => <Tag>{value}</Tag>,
    },
    {
      title: "Last success",
      dataIndex: "lastSuccessAt",
      key: "lastSuccessAt",
      width: 180,
      render: (value?: string) => <span className="mono" style={{ fontSize: 12 }}>{formatTime(value)}</span>,
    },
    {
      title: "Last error",
      dataIndex: "lastError",
      key: "lastError",
      render: (value: string | undefined, record: NotificationChannelStatus) => value ? (
        <div>
          <Text type="danger">{value}</Text>
          <div><Text type="secondary" style={{ fontSize: 12 }}>{formatTime(record.lastErrorAt)}</Text></div>
        </div>
      ) : "—",
    },
    { title: "Pending", dataIndex: "pending", key: "pending", width: 90 },
    {
      title: <Tooltip title="Events given up on: expired after 24 hours, rejected by the receiver, or removed from a full queue">Dropped</Tooltip>,
      dataIndex: "dropped",
      key: "dropped",
      width: 90,
    },
    {
      title: "",
      key: "test",
      width: 120,
      render: (_: unknown, record: NotificationChannelStatus) => (
        <Tooltip title={canAdmin ? undefined : "Admin role required"}>
          <Button
            size="small"
            disabled={!canAdmin || (testing !== null && testing !== record.name)}
            loading={testing === record.name}
            onClick={() => void sendTest(record.name)}
          >
            Send test
          </Button>
        </Tooltip>
      ),
    },
  ];

  const active = data?.active ?? [];
  const history = data?.history ?? [];
  const rules = data?.rules ?? [];
  const channels = data?.notifications ?? [];

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>Alerts</Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {data && <Text type="secondary">evaluated every {formatDuration(data.evaluationIntervalSeconds)}</Text>}
      </Space>
      <ErrorAlert error={error} />

      {data && !data.enabled && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Alert evaluation is disabled"
          description="Set alerts.enabled: true in the configuration and restart to evaluate the built-in rules."
        />
      )}

      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
        <Stat label="Critical" value={data?.summary.critical ?? 0} color="var(--cc-red)" />
        <Stat label="Warning" value={data?.summary.warning ?? 0} color="var(--cc-yellow)" />
        <Stat label="Acknowledged" value={data?.summary.acknowledged ?? 0} />
      </div>

      <Card>
        <Tabs
          activeKey={params.get("tab") ?? "active"}
          onChange={(tab) => setParams({ tab }, { replace: true })}
          items={[
            {
              key: "active",
              label: `Active (${active.length})`,
              children: (
                <Table
                  size="small"
                  dataSource={active}
                  rowKey="id"
                  loading={loading}
                  pagination={{ pageSize: 20, hideOnSinglePage: true }}
                  scroll={{ x: 1200 }}
                  locale={{ emptyText: "No active alerts" }}
                  columns={activeColumns}
                />
              ),
            },
            {
              key: "history",
              label: `History (${history.length})`,
              children: (
                <Table
                  size="small"
                  dataSource={history}
                  rowKey="id"
                  loading={loading}
                  pagination={{ pageSize: 20, hideOnSinglePage: true }}
                  scroll={{ x: 1000 }}
                  locale={{ emptyText: "No resolved alerts yet" }}
                  columns={historyColumns}
                />
              ),
            },
            {
              key: "rules",
              label: `Rules (${rules.length})`,
              children: data ? <AlertRulesTab data={data} refresh={refresh} /> : null,
            },
            {
              key: "notifications",
              label: `Notification channels (${channels.length})`,
              children: (
                <Table
                  size="small"
                  dataSource={channels}
                  rowKey="name"
                  loading={loading}
                  pagination={false}
                  scroll={{ x: 1000 }}
                  locale={{ emptyText: "No channels. Add them under alerts.notifications in the configuration and restart." }}
                  columns={channelColumns}
                />
              ),
            },
          ]}
        />
      </Card>
    </div>
  );
}
