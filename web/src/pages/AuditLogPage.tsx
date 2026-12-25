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

import { Button, Card, Space, Table, Tag, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getAuditLog } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Title, Text } = Typography;

function roleColor(role: string): string {
  if (role === "admin") return "gold";
  if (role === "operator") return "blue";
  return "default";
}

function outcomeColor(outcome: string): string {
  if (outcome === "success") return "green";
  if (outcome === "denied") return "orange";
  return "red";
}

export default function AuditLogPage() {
  const { data, loading, refreshing, error, refresh } = useApi(() => getAuditLog(200), []);

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Audit Log
        </Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>
          Refresh
        </Button>
      </Space>
      <ErrorAlert error={error} />
      <Card
        title={`Recent management actions (${data?.entries.length ?? 0})`}
        extra={<Text type="secondary">Admin-only view · newest first</Text>}
      >
        <Table
          size="small"
          dataSource={data?.entries ?? []}
          rowKey="id"
          loading={loading}
          pagination={{ pageSize: 50 }}
          scroll={{ x: 1100 }}
          columns={[
            {
              title: "Time",
              dataIndex: "time",
              key: "time",
              width: 220,
              render: (value: string) => (
                <span className="mono" style={{ whiteSpace: "nowrap" }}>{new Date(value).toLocaleString()}</span>
              ),
            },
            { title: "User", dataIndex: "user", key: "user", width: 150 },
            {
              title: "Role",
              dataIndex: "role",
              key: "role",
              width: 110,
              render: (value: string) =>
                value ? <Tag color={roleColor(value)}>{value}</Tag> : <Text type="secondary">—</Text>,
            },
            { title: "Action", dataIndex: "action", key: "action", width: 230 },
            { title: "Target", dataIndex: "target", key: "target", width: 260 },
            {
              title: "Outcome",
              dataIndex: "outcome",
              key: "outcome",
              width: 110,
              render: (value: string) => <Tag color={outcomeColor(value)}>{value}</Tag>,
            },
            { title: "HTTP", dataIndex: "status", key: "status", width: 80 },
            { title: "Client IP", dataIndex: "clientIp", key: "clientIp", width: 140 },
          ]}
        />
      </Card>
    </div>
  );
}
