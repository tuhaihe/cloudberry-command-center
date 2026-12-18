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

import { useState, useMemo } from "react";
import { Table, Card, Typography, Button, Space, Input, Select } from "antd";
import { ReloadOutlined, CopyOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getConfiguration, type GpSetting } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Title } = Typography;

export default function ConfigurationPage() {
  const config = useApi(() => getConfiguration(), []);
  const [searchText, setSearchText] = useState("");
  const [categoryFilter, setCategoryFilter] = useState<string | undefined>(
    undefined
  );
  const [sourceFilter, setSourceFilter] = useState<string | undefined>(
    undefined
  );

  // Extract unique categories and sources for filter dropdowns
  const categories = useMemo(() => {
    const cats = new Set<string>();
    config.data?.settings?.forEach((s) => cats.add(s.category));
    return Array.from(cats).sort();
  }, [config.data]);

  const sources = useMemo(() => {
    const srcs = new Set<string>();
    config.data?.settings?.forEach((s) => srcs.add(s.source));
    return Array.from(srcs).sort();
  }, [config.data]);

  // Filter settings based on search and filter criteria
  const filteredSettings = useMemo(() => {
    return (
      config.data?.settings?.filter((setting) => {
        const matchesSearch =
          searchText === "" ||
          setting.name.toLowerCase().includes(searchText.toLowerCase()) ||
          setting.short_desc
            .toLowerCase()
            .includes(searchText.toLowerCase());
        const matchesCategory =
          categoryFilter === undefined || setting.category === categoryFilter;
        const matchesSource =
          sourceFilter === undefined || setting.source === sourceFilter;
        return matchesSearch && matchesCategory && matchesSource;
      }) || []
    );
  }, [config.data?.settings, searchText, categoryFilter, sourceFilter]);

  const columns = [
    {
      title: "Parameter Name",
      dataIndex: "name",
      key: "name",
      width: 200,
      fixed: "left" as const,
      render: (name: string) => (
        <code style={{ fontSize: 11, wordBreak: "break-word" }}>{name}</code>
      ),
    },
    {
      title: "Value",
      dataIndex: "setting",
      key: "setting",
      width: 150,
      render: (value: string) => (
        <code style={{ fontSize: 11, wordBreak: "break-word" }}>{value}</code>
      ),
    },
    {
      title: "Unit",
      dataIndex: "unit",
      key: "unit",
      width: 100,
    },
    {
      title: "Category",
      dataIndex: "category",
      key: "category",
      width: 120,
    },
    {
      title: "Description",
      dataIndex: "short_desc",
      key: "short_desc",
      width: 300,
    },
    {
      title: "Default",
      dataIndex: "default_setting",
      key: "default_setting",
      width: 150,
      render: (value: string) => (
        <code style={{ fontSize: 11, wordBreak: "break-word" }}>{value}</code>
      ),
    },
    {
      title: "Source",
      dataIndex: "source",
      key: "source",
      width: 150,
    },
    {
      title: "Action",
      key: "action",
      width: 80,
      fixed: "right" as const,
      render: (_: unknown, record: GpSetting) => (
        <Button
          type="text"
          size="small"
          icon={<CopyOutlined />}
          onClick={() => {
            navigator.clipboard.writeText(record.name);
          }}
          title="Copy parameter name"
        />
      ),
    },
  ];

  return (
    <div>
      <Title level={3}>Database Configuration</Title>
      <ErrorAlert error={config.error} />

      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <Space wrap>
            <Input
              placeholder="Search parameter name or description..."
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              style={{ width: 300 }}
            />
            <Select
              placeholder="Filter by category"
              allowClear
              style={{ width: 150 }}
              value={categoryFilter}
              onChange={setCategoryFilter}
              options={categories.map((cat) => ({
                label: cat,
                value: cat,
              }))}
            />
            <Select
              placeholder="Filter by source"
              allowClear
              style={{ width: 150 }}
              value={sourceFilter}
              onChange={setSourceFilter}
              options={sources.map((src) => ({
                label: src,
                value: src,
              }))}
            />
            <Button
              icon={<ReloadOutlined />}
              onClick={config.refresh}
              loading={config.loading}
            >
              Refresh
            </Button>
          </Space>
          <div style={{ fontSize: 12, color: "#666" }}>
            Showing {filteredSettings.length} of {config.data?.settings?.length || 0} parameters
          </div>
        </Space>
      </Card>

      <Card>
        <Table
          columns={columns}
          dataSource={filteredSettings}
          loading={config.loading}
          pagination={{ pageSize: 50, showSizeChanger: true }}
          rowKey={(record) => record.name}
          scroll={{ x: 1500 }}
          size="small"
        />
      </Card>
    </div>
  );
}
