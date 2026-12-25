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

import { useRef, useState } from "react";
import { Alert, Button, Card, Checkbox, Input, Select, Space, Spin, Table, Tabs, Tag, Typography } from "antd";
import { ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { Link } from "react-router-dom";
import { useApi } from "../hooks/useApi";
import {
  getExtensions,
  getDatabases,
  type PgExtensionInfo,
  type PgAvailableExtensionInfo,
  type DatabaseExtensionsInfo,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import ExtensionConsistencyTab from "./ExtensionConsistencyTab";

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
  // The server caches the lists, so the Refresh button must ask for new ones.
  const forceRefresh = useRef(false);
  const extensions = useApi((signal) => getExtensions(forceRefresh.current, { signal }), []);
  const refreshing = extensions.loading || extensions.refreshing;
  const refresh = () => {
    forceRefresh.current = true;
    databases.refresh();
    extensions.refresh();
  };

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
      <Button icon={<ReloadOutlined />} onClick={refresh} loading={refreshing}>
        Refresh
      </Button>
      {extensions.data && (
        <Text type="secondary">Updated at {new Date(extensions.data.readAt).toLocaleTimeString()}</Text>
      )}
    </Space>
  );

  const tabItems = [
    {
      key: "installed",
      label: "Installed Extensions",
      children: (
        <>
          <Card style={{ marginBottom: 16 }}>{sharedFilters}</Card>

          <Card>
            <Spin spinning={refreshing}>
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
            <Spin spinning={refreshing}>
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
      children: <ExtensionConsistencyTab />,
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
