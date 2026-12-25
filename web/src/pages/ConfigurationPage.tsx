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
import { useSearchParams } from "react-router-dom";
import { Table, Tabs, Card, Typography, Button, Space, Input, Select, message } from "antd";
import { ReloadOutlined, CopyOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getConfiguration } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { useCan } from "../hooks/useCan";
import HbaTab from "./HbaTab";

const { Title } = Typography;

export default function ConfigurationPage() {
  const isAdmin = useCan("admin");
  const [params, setParams] = useSearchParams();
  const tab = isAdmin && params.get("tab") === "hba" ? "hba" : "parameters";
  return (
    <div>
      <Title level={3}>Database Configuration</Title>
      {isAdmin ? (
        <Tabs
          activeKey={tab}
          onChange={(key) => setParams(key === "hba" ? { tab: key } : {})}
          destroyInactiveTabPane
          items={[
            { key: "parameters", label: "Parameters", children: <ParametersTab /> },
            { key: "hba", label: "Client access (pg_hba.conf)", children: <HbaTab /> },
          ]}
        />
      ) : <ParametersTab />}
    </div>
  );
}

function ParametersTab() {
  const config = useApi((signal) => getConfiguration({ signal }), []);
  const [searchText, setSearchText] = useState("");
  const [categoryFilter, setCategoryFilter] = useState<string | undefined>(
    undefined
  );
  const [sourceFilter, setSourceFilter] = useState<string | undefined>(
    undefined
  );

  const copyParameterName = (name: string) => {
    navigator.clipboard.writeText(name)
      .then(() => message.success(`Copied ${name}`))
      .catch(() => message.error("Failed to copy parameter name"));
  };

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
      width: 230,
      fixed: "left" as const,
      render: (name: string) => (
        <div style={{ display: "flex", alignItems: "center", gap: 4, minWidth: 0 }}>
          <code style={{ fontSize: 11, wordBreak: "break-word" }}>{name}</code>
          <Button
            type="text"
            size="small"
            icon={<CopyOutlined />}
            onClick={() => copyParameterName(name)}
            title="Copy parameter name"
            aria-label={`Copy parameter name ${name}`}
            style={{ flexShrink: 0, width: 22, height: 20, minWidth: 22, padding: 0 }}
          />
        </div>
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
  ];

  return (
    <div>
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
          <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>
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
          scroll={{ x: 1200 }}
          size="small"
        />
      </Card>
    </div>
  );
}
