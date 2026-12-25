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
import { Alert, Button, Card, Checkbox, Input, Select, Space, Spin, Table, Tabs, Tag, Typography } from "antd";
import {
  ReloadOutlined,
  CheckCircleOutlined,
  ExclamationCircleOutlined,
  QuestionCircleOutlined,
  SearchOutlined,
} from "@ant-design/icons";
import { Link } from "react-router-dom";
import { useApi } from "../hooks/useApi";
import {
  getExtensions,
  getDatabases,
  getExtensionConsistency,
  type PgExtensionInfo,
  type PgAvailableExtensionInfo,
  type DatabaseExtensionsInfo,
  type ExtensionConsistencyCheckResult,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Title, Text } = Typography;

interface AvailableRow extends PgAvailableExtensionInfo {
  installedDatabases: string[];
  installedVersion: string;
  installedInScope: boolean;
}

export default function ExtensionsPage() {
  const [selectedDb, setSelectedDb] = useState<string | undefined>(undefined);
  const [availableSearch, setAvailableSearch] = useState("");
  const [installableOnly, setInstallableOnly] = useState(false);

  const databases = useApi((signal) => getDatabases({ signal }), []);
  const extensions = useApi((signal) => getExtensions(undefined, { signal }), []);
  const consistency = useApi((signal) => getExtensionConsistency({ signal }), []);

  const allDatabaseExtensions: DatabaseExtensionsInfo[] = extensions.data?.databases ?? [];
  const failedDatabaseExtensions = allDatabaseExtensions.filter((db) => db.error);
  const visibleDatabaseExtensions = selectedDb
    ? allDatabaseExtensions.filter((db) => db.databaseName === selectedDb)
    : allDatabaseExtensions;

  const allExtensions: (PgExtensionInfo & { databaseName: string })[] = [];
  visibleDatabaseExtensions.forEach((db) => {
    db.extensions?.forEach((ext) => {
      allExtensions.push({ ...ext, databaseName: db.databaseName });
    });
  });

  const installedByDatabase = new Map<string, Map<string, string>>();
  allDatabaseExtensions.forEach((db) => {
    const installed = new Map<string, string>();
    db.extensions?.forEach((ext) => installed.set(ext.name, ext.installedVersion));
    installedByDatabase.set(db.databaseName, installed);
  });

  const availableRows: AvailableRow[] = (extensions.data?.available ?? []).map((ext) => {
    const installedDatabases = allDatabaseExtensions
      .filter((db) => db.extensions?.some((installed) => installed.name === ext.name))
      .map((db) => db.databaseName);
    const installedVersion = (selectedDb ? installedByDatabase.get(selectedDb)?.get(ext.name) : "") ?? "";
    return {
      ...ext,
      installedDatabases,
      installedVersion,
      installedInScope: selectedDb ? installedVersion !== "" : installedDatabases.length > 0,
    };
  });

  const query = availableSearch.trim().toLowerCase();
  const filteredAvailable = availableRows.filter((row) => {
    if (installableOnly && row.installedInScope) return false;
    if (!query) return true;
    return row.name.toLowerCase().includes(query) || row.comment.toLowerCase().includes(query);
  });

  const sharedFilters = (
    <Space wrap>
      <Select
        placeholder="All databases"
        allowClear
        style={{ width: 250 }}
        value={selectedDb}
        onChange={setSelectedDb}
        loading={databases.loading}
        options={databases.data?.databases?.map((db: string) => ({
          value: db,
          label: db,
        }))}
      />
      <Button icon={<ReloadOutlined />} onClick={extensions.refresh} loading={extensions.loading || extensions.refreshing}>
        Refresh
      </Button>
    </Space>
  );

  const consistencyColumns = [
    {
      title: "Extension Name",
      dataIndex: "extensionName",
      key: "extensionName",
      width: 200,
      render: (name: string) => <code>{name}</code>,
    },
    {
      title: "Status",
      dataIndex: "isConsistent",
      key: "isConsistent",
      width: 120,
      render: (_consistent: boolean, record: ExtensionConsistencyCheckResult) =>
        record.checkStatus === "consistent" ? (
          <Tag icon={<CheckCircleOutlined />} color="green">
            Consistent
          </Tag>
        ) : record.checkStatus === "inconsistent" ? (
          <Tag icon={<ExclamationCircleOutlined />} color="red">
            Inconsistent
          </Tag>
        ) : (
          <Tag icon={<QuestionCircleOutlined />} color="default">
            Not checked
          </Tag>
        ),
    },
    {
      title: "Databases",
      dataIndex: "databases",
      key: "databases",
      width: 300,
      render: (dbs: string[]) => dbs.join(", "),
    },
  ];

  const tabItems = [
    {
      key: "installed",
      label: "Installed Extensions",
      children: (
        <>
          <Card style={{ marginBottom: 16 }}>{sharedFilters}</Card>

          <Card>
            <Spin spinning={extensions.loading}>
              <Table
                dataSource={allExtensions}
                rowKey={(r) => `${r.databaseName}-${r.name}`}
                size="small"
                pagination={{ pageSize: 50, showSizeChanger: true }}
                columns={[
                  { title: "Database", dataIndex: "databaseName", width: 180 },
                  { title: "Extension", dataIndex: "name", width: 200 },
                  {
                    title: "Installed Version",
                    dataIndex: "installedVersion",
                    width: 150,
                  },
                  {
                    title: "Default Version",
                    dataIndex: "defaultVersion",
                    width: 150,
                  },
                  {
                    title: "Description",
                    dataIndex: "comment",
                    ellipsis: true,
                  },
                ]}
              />
            </Spin>
          </Card>
        </>
      ),
    },
    {
      key: "available",
      label: `Available Extensions (${extensions.data?.available?.length ?? "…"})`,
      children: (
        <>
          <Card style={{ marginBottom: 16 }}>
            <Space wrap size={[12, 8]}>
              {sharedFilters}
              <Input
                allowClear
                prefix={<SearchOutlined />}
                placeholder="Search extension or description"
                value={availableSearch}
                onChange={(event) => setAvailableSearch(event.target.value)}
                style={{ width: 280 }}
              />
              <Checkbox
                checked={installableOnly}
                onChange={(event) => setInstallableOnly(event.target.checked)}
              >
                Installable only
              </Checkbox>
              <Text type="secondary">
                {filteredAvailable.length} of {availableRows.length} extensions
              </Text>
            </Space>
          </Card>

          <Alert
            type="info"
            showIcon
            message="Available extensions are read-only here"
            description={
              <span>
                These extensions are present on the cluster but not necessarily installed in a database.
                To install one, run <code>CREATE EXTENSION &lt;name&gt;;</code> in the{" "}
                <Link to="/sql-editor">SQL Editor</Link> with an appropriate role.
              </span>
            }
            style={{ marginBottom: 16 }}
          />

          <Card>
            <Spin spinning={extensions.loading}>
              <Table
                dataSource={filteredAvailable}
                rowKey={(row: AvailableRow) => row.name}
                size="small"
                pagination={{ pageSize: 50, showSizeChanger: true }}
                columns={[
                  {
                    title: "Extension",
                    dataIndex: "name",
                    width: 230,
                    render: (name: string) => <code>{name}</code>,
                  },
                  {
                    title: "Default Version",
                    dataIndex: "defaultVersion",
                    width: 140,
                    render: (version: string) => version || "—",
                  },
                  {
                    title: selectedDb ? "Installed Version" : "Installed In",
                    key: "installed",
                    width: 240,
                    render: (_: unknown, row: AvailableRow) => {
                      if (selectedDb) {
                        return row.installedVersion
                          ? <Tag color="green">{row.installedVersion}</Tag>
                          : <Tag>Not installed</Tag>;
                      }
                      if (row.installedDatabases.length === 0) return <Tag>Not installed</Tag>;
                      return (
                        <Space wrap size={[4, 4]}>
                          {row.installedDatabases.map((database) => (
                            <Tag key={database} color="green">{database}</Tag>
                          ))}
                        </Space>
                      );
                    },
                  },
                  {
                    title: "Description",
                    dataIndex: "comment",
                    ellipsis: true,
                    render: (comment: string) => comment || "—",
                  },
                ]}
              />
            </Spin>
          </Card>
        </>
      ),
    },
    {
      key: "consistency",
      label: "Consistency Check",
      children: (
        <>
          <ErrorAlert error={consistency.error} />

          <Card style={{ marginBottom: 16 }}>
            <Space direction="vertical" style={{ width: "100%" }}>
              {consistency.data?.checked ? (
                <div>
                  <div style={{ fontSize: 12, color: "var(--cc-text-secondary)", marginBottom: 8 }}>
                    Overall Health
                  </div>
                  <div style={{ display: "flex", gap: 32 }}>
                    <div>
                      <div style={{ fontSize: 24, fontWeight: "bold", color: "var(--cc-green)" }}>
                        {consistency.data.summary.consistentCount}
                      </div>
                      <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>Consistent</div>
                    </div>
                    <div>
                      <div style={{ fontSize: 24, fontWeight: "bold", color: "var(--cc-red)" }}>
                        {consistency.data.summary.inconsistentCount}
                      </div>
                      <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>Inconsistent</div>
                    </div>
                    <div>
                      <div style={{ fontSize: 24, fontWeight: "bold" }}>
                        {consistency.data.summary.totalExtensions}
                      </div>
                      <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>Total</div>
                    </div>
                  </div>
                </div>
              ) : (
                <Alert
                  type="info"
                  showIcon
                  message="Host-level consistency has not been checked"
                  description="This view only lists extension metadata returned by the coordinator. Extension versions, files and installation state on segment hosts are not compared, so no consistent or inconsistent result is assigned."
                />
              )}
              <Button icon={<ReloadOutlined />} onClick={consistency.refresh} loading={consistency.loading || consistency.refreshing}>
                {consistency.data?.checked ? "Check Consistency" : "Reload coordinator list"}
              </Button>
            </Space>
          </Card>

          <Card>
            <Table
              dataSource={consistency.data?.results}
              rowKey={(r: ExtensionConsistencyCheckResult) => r.extensionName}
              size="small"
              pagination={{ pageSize: 50, showSizeChanger: true }}
              columns={consistencyColumns}
              loading={consistency.loading}
            />
          </Card>
        </>
      ),
    },
  ];

  return (
    <div>
      <Title level={3}>Extensions</Title>
      <ErrorAlert error={databases.error} />
      <ErrorAlert error={extensions.error} />
      {failedDatabaseExtensions.length > 0 && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message={`Extension inventory failed for ${failedDatabaseExtensions.length} database${
            failedDatabaseExtensions.length === 1 ? "" : "s"
          }`}
          description={
            <Space direction="vertical" size={2}>
              {failedDatabaseExtensions.map((db) => (
                <span key={db.databaseName}>
                  <code>{db.databaseName}</code>: {db.error}
                </span>
              ))}
            </Space>
          }
        />
      )}
      {extensions.data?.availableError && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Available extensions could not be loaded"
          description={`${extensions.data.availableError} Installed extensions are still shown.`}
        />
      )}

      <Tabs items={tabItems} />
    </div>
  );
}
