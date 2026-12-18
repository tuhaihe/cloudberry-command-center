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

import { Table, Card, Typography, Button, Space, Tag } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getClusterHealth, type SegmentInfo } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Title } = Typography;

export default function ClusterPage() {
  const clusterHealth = useApi(() => getClusterHealth(), []);

  const statusColor = (status: string) => {
    return status === "u" ? "green" : "red";
  };

  const statusLabel = (status: string) => {
    return status === "u" ? "Up" : "Down";
  };

  const roleLabel = (role: string) => {
    return role === "p" ? "Primary" : "Mirror";
  };

  const modeColor = (mode: string) => {
    return mode === "c" ? "blue" : "orange";
  };

  const modeLabel = (mode: string) => {
    return mode === "c" ? "Synchronized" : "Not In Sync";
  };

  const columns = [
    {
      title: "DBID",
      dataIndex: "dbid",
      key: "dbid",
      width: 80,
      sorter: (a: SegmentInfo, b: SegmentInfo) => a.dbid - b.dbid,
    },
    {
      title: "Content",
      dataIndex: "content",
      key: "content",
      width: 100,
      sorter: (a: SegmentInfo, b: SegmentInfo) => a.content - b.content,
    },
    {
      title: "Role",
      dataIndex: "role",
      key: "role",
      width: 100,
      render: (role: string) => roleLabel(role),
    },
    {
      title: "Preferred Role",
      dataIndex: "preferredRole",
      key: "preferredRole",
      width: 120,
      render: (role: string) => roleLabel(role),
    },
    {
      title: "Status",
      dataIndex: "status",
      key: "status",
      width: 100,
      render: (status: string) => (
        <Tag color={statusColor(status)}>{statusLabel(status)}</Tag>
      ),
      sorter: (a: SegmentInfo, b: SegmentInfo) =>
        (b.status === "u" ? 1 : 0) - (a.status === "u" ? 1 : 0),
    },
    {
      title: "Mode",
      dataIndex: "mode",
      key: "mode",
      width: 120,
      render: (mode: string) => (
        <Tag color={modeColor(mode)}>{modeLabel(mode)}</Tag>
      ),
    },
    {
      title: "Hostname",
      dataIndex: "hostname",
      key: "hostname",
      width: 150,
    },
    {
      title: "Address",
      dataIndex: "address",
      key: "address",
      width: 150,
    },
    {
      title: "Port",
      dataIndex: "port",
      key: "port",
      width: 80,
    },
    {
      title: "Data Directory",
      dataIndex: "datadir",
      key: "datadir",
      width: 200,
    },
  ];

  // Calculate cluster health summary
  const segments = clusterHealth.data?.segments || [];
  const totalSegments = segments.length;
  const downSegments = segments.filter((s) => s.status === "d").length;
  const notInSyncSegments = segments.filter((s) => s.mode === "r").length;
  const unbalanced = segments.filter(
    (s) => s.role !== s.preferredRole
  ).length;

  return (
    <div>
      <Title level={3}>Cluster Health</Title>
      <ErrorAlert error={clusterHealth.error} />

      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <div style={{ display: "flex", gap: 32 }}>
            <div>
              <div style={{ fontSize: 12, color: "#666" }}>Total Segments</div>
              <div style={{ fontSize: 24, fontWeight: "bold" }}>
                {totalSegments}
              </div>
            </div>
            <div>
              <div style={{ fontSize: 12, color: "#666" }}>Down Segments</div>
              <div
                style={{
                  fontSize: 24,
                  fontWeight: "bold",
                  color: downSegments > 0 ? "#ff4d4f" : "#52c41a",
                }}
              >
                {downSegments}
              </div>
            </div>
            <div>
              <div style={{ fontSize: 12, color: "#666" }}>
                Not In Sync
              </div>
              <div
                style={{
                  fontSize: 24,
                  fontWeight: "bold",
                  color: notInSyncSegments > 0 ? "#faad14" : "#52c41a",
                }}
              >
                {notInSyncSegments}
              </div>
            </div>
            <div>
              <div style={{ fontSize: 12, color: "#666" }}>Unbalanced</div>
              <div
                style={{
                  fontSize: 24,
                  fontWeight: "bold",
                  color: unbalanced > 0 ? "#faad14" : "#52c41a",
                }}
              >
                {unbalanced}
              </div>
            </div>
          </div>
          <Button
            icon={<ReloadOutlined />}
            onClick={clusterHealth.refresh}
            loading={clusterHealth.loading}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card>
        <Table
          columns={columns}
          dataSource={segments}
          loading={clusterHealth.loading}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          rowKey={(record) => record.dbid}
          scroll={{ x: 1200 }}
          size="small"
        />
      </Card>
    </div>
  );
}
