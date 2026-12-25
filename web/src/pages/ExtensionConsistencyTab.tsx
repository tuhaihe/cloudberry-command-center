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

import { Alert, Button, Card, Space, Statistic, Table, Tag, Typography } from "antd";
import { CheckCircleOutlined, ExclamationCircleOutlined, ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getExtensionConsistency, type ExtensionConsistencyCheckResult } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Text } = Typography;

const columns = [
  {
    title: "Extension",
    dataIndex: "extensionName",
    width: 200,
    render: (name: string) => <code>{name}</code>,
  },
  {
    title: "Status",
    dataIndex: "isConsistent",
    width: 140,
    render: (consistent: boolean) =>
      consistent ? (
        <Tag icon={<CheckCircleOutlined />} color="green">Consistent</Tag>
      ) : (
        <Tag icon={<ExclamationCircleOutlined />} color="red">Inconsistent</Tag>
      ),
  },
  {
    title: "Databases",
    dataIndex: "databases",
    width: 260,
    render: (databases: string[]) => databases.join(", "),
  },
  {
    title: "Differences",
    dataIndex: "problems",
    render: (problems: ExtensionConsistencyCheckResult["problems"]) =>
      problems.length === 0 ? "—" : (
        <Space direction="vertical" size={2}>
          {problems.map((problem) => (
            <span key={`${problem.host} ${problem.message}`}>
              <code>{problem.host}</code>: {problem.message}
            </span>
          ))}
        </Space>
      ),
  },
];

/** Compares the extensions on the segments with the coordinator. The check runs when the tab opens. */
export default function ExtensionConsistencyTab() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getExtensionConsistency({ signal }), []);
  const checking = loading || refreshing;

  return (
    <>
      <ErrorAlert error={error} />
      {data && data.databaseErrors.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Some databases could not be checked"
          description={data.databaseErrors.map((failure) => (
            <div key={failure.database}>
              <code>{failure.database}</code>: {failure.error}
            </div>
          ))}
        />
      )}
      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" size={12}>
          {data && (
            <Space size={40}>
              <Statistic title="Consistent" value={data.summary.consistentCount} valueStyle={{ color: "var(--cc-green)" }} />
              <Statistic
                title="Inconsistent"
                value={data.summary.inconsistentCount}
                valueStyle={data.summary.inconsistentCount > 0 ? { color: "var(--cc-red)" } : undefined}
              />
              <Statistic title="Hosts compared" value={data.hosts.length} />
            </Space>
          )}
          <Space wrap>
            <Button icon={<ReloadOutlined />} onClick={refresh} loading={checking}>
              Check again
            </Button>
            {data && <Text type="secondary">Checked at {new Date(data.checkedAt).toLocaleTimeString()}</Text>}
          </Space>
          <Text type="secondary">
            Compares the extension files and the catalog of every database on the coordinator and on each host with an
            acting primary segment. The standby coordinator, hosts with only mirrors, and shared libraries are not checked.
          </Text>
        </Space>
      </Card>
      <Card>
        <Table
          dataSource={data?.results}
          rowKey="extensionName"
          size="small"
          pagination={{ pageSize: 50, showSizeChanger: true }}
          columns={columns}
          loading={checking}
        />
      </Card>
    </>
  );
}
