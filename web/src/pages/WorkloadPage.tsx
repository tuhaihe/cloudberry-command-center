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

import { Alert, Button, Card, Progress, Space, Spin, Table, Tag, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { Link } from "react-router-dom";
import { getWorkloadQueues, type ResourceQueueInfo } from "../api/client";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { useResourceManager } from "../hooks/useResourceManager";
import ErrorAlert from "../components/ErrorAlert";
import ResourceGroupsPage from "./ResourceGroupsPage";

const { Title, Text } = Typography;

function ratio(value: number, limit: number): string {
  return `${value} / ${limit < 0 ? "∞" : limit}`;
}

function percent(value: number, limit: number): number {
  if (limit <= 0) return 0;
  return Math.min(100, Math.max(0, Math.round((value / limit) * 100)));
}

function Stat({ label, value, color }: { label: string; value: number; color?: string }) {
  return (
    <Card size="small" styles={{ body: { padding: "12px 16px" } }}>
      <Text type="secondary" style={{ fontSize: 12 }}>{label}</Text>
      <div style={{ fontSize: 26, fontWeight: 700, color }}>{value}</div>
    </Card>
  );
}

/** The resource groups or the resource queues, whichever the cluster uses. */
export default function WorkloadPage() {
  const { data, error, loading, usesResourceGroups } = useResourceManager();
  if (loading) return <Spin />;
  if (!data) return <ErrorAlert error={error} />;
  return usesResourceGroups ? <ResourceGroupsPage /> : <ResourceQueuesPage />;
}

function ResourceQueuesPage() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getWorkloadQueues({ signal }), []);
  useLiveRefresh(refresh);
  const queues = data?.queues ?? [];
  const roles = new Set(queues.flatMap((queue) => queue.roles));
  const holders = queues.reduce((sum, queue) => sum + queue.usage.holders, 0);
  const waiters = queues.reduce((sum, queue) => sum + queue.usage.waiters, 0);

  const columns = [
    {
      title: "Queue",
      dataIndex: "name",
      key: "name",
      width: 180,
      render: (name: string) => <Text strong className="mono">{name}</Text>,
    },
    {
      title: "Active statements",
      key: "activeStatements",
      width: 220,
      render: (_: unknown, queue: ResourceQueueInfo) => (
        <div>
          <div className="mono">{ratio(queue.usage.holders, queue.countLimit)}</div>
          <Progress percent={percent(queue.usage.holders, queue.countLimit)} size="small" showInfo={false} />
        </div>
      ),
    },
    {
      title: "Cost",
      key: "cost",
      width: 170,
      render: (_: unknown, queue: ResourceQueueInfo) => (
        <span className="mono">{ratio(queue.usage.costValue, queue.costLimit)}</span>
      ),
    },
    {
      title: "Memory",
      key: "memory",
      width: 170,
      render: (_: unknown, queue: ResourceQueueInfo) => (
        <span className="mono">{ratio(queue.usage.memoryValue, queue.usage.memoryLimit)}</span>
      ),
    },
    {
      title: "Waiting",
      dataIndex: ["usage", "waiters"],
      key: "waiters",
      width: 110,
      render: (value: number) => <Tag color={value > 0 ? "orange" : "default"}>{value}</Tag>,
    },
    {
      title: "Roles",
      dataIndex: "roles",
      key: "roles",
      render: (names: string[]) => (
        names.length === 0
          ? <Text type="secondary">—</Text>
          : <Space wrap size={[4, 4]}>{names.map((name) => <Tag key={name} className="mono">{name}</Tag>)}</Space>
      ),
    },
    {
      title: "Queries",
      key: "queries",
      width: 110,
      render: () => <Link to="/queries">View →</Link>,
    },
  ];

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>Resource Queues</Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {data && <Tag color="blue">resource manager: {data.mode}</Tag>}
      </Space>
      <ErrorAlert error={error} />

      {data && !data.supported && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="No resource queues"
          description={data.message}
        />
      )}

      {data?.supported && (
        <>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 16 }}
            message="Read-only resource queue view"
            description="This cluster uses resource queues. Settings, assigned roles and live holders/waiters are shown from pg_resqueue and gp_toolkit.gp_resqueue_status. They cannot be changed here."
          />
          <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
            <Stat label="Resource queues" value={queues.length} />
            <Stat label="Holders (running)" value={holders} color="var(--cc-green)" />
            <Stat label="Waiting" value={waiters} color={waiters > 0 ? "var(--cc-yellow)" : undefined} />
            <Stat label="Assigned roles" value={roles.size} />
          </div>
          <Card>
            <Table<ResourceQueueInfo>
              size="small"
              dataSource={queues}
              rowKey="oid"
              loading={loading}
              pagination={false}
              scroll={{ x: 1150 }}
              columns={columns}
              expandable={{
                expandedRowRender: (queue) => (
                  <div style={{ display: "grid", gridTemplateColumns: "minmax(0, 1fr) minmax(0, 1fr)", gap: 24 }}>
                    <div>
                      <Text strong>Queue settings</Text>
                      <Table
                        size="small"
                        rowKey="name"
                        pagination={false}
                        dataSource={queue.attributes}
                        columns={[
                          { title: "Attribute", dataIndex: "name", key: "name" },
                          { title: "Value", dataIndex: "value", key: "value", render: (value: string) => <span className="mono">{value}</span> },
                        ]}
                      />
                    </div>
                    <div>
                      <Text strong>Assigned roles</Text>
                      <div style={{ marginTop: 8 }}>
                        {queue.roles.length === 0
                          ? <Text type="secondary">No non-system roles assigned</Text>
                          : <Space wrap>{queue.roles.map((role) => <Tag key={role} className="mono">{role}</Tag>)}</Space>}
                      </div>
                      <div style={{ marginTop: 16 }}>
                        <Text type="secondary">
                          holders={queue.usage.holders} · waiters={queue.usage.waiters} · cost={queue.usage.costValue} · memory={queue.usage.memoryValue}
                        </Text>
                      </div>
                    </div>
                  </div>
                ),
              }}
            />
          </Card>
        </>
      )}
    </div>
  );
}
