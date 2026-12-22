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

import { useMemo, useState } from "react";
import { Alert, Button, Card, Input, Space, Table, Tag, Typography } from "antd";
import { ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { getRoles, type DatabaseRoleInfo } from "../api/client";
import { useApi } from "../hooks/useApi";
import ErrorAlert from "../components/ErrorAlert";

const { Title, Text, Paragraph } = Typography;

function permissionColor(role: string): string {
  if (role === "admin") return "gold";
  if (role === "operator") return "blue";
  return "default";
}

function sourceLabel(source: string): string {
  if (source === "admin_roles") return "admin_roles";
  if (source === "operator_roles") return "operator_roles";
  if (source === "superuser") return "superuser";
  if (source === "basic_roles") return "basic_roles";
  if (source === "default_role") return "default: own work only";
  return "default read-only";
}

function Attributes({ role }: { role: DatabaseRoleInfo }) {
  const tags: string[] = [];
  if (role.superuser) tags.push("SUPERUSER");
  if (role.createDb) tags.push("CREATEDB");
  if (role.createRole) tags.push("CREATEROLE");
  if (role.inherit) tags.push("INHERIT");
  if (tags.length === 0) return <Text type="secondary">—</Text>;
  return (
    <Space wrap size={[4, 4]}>
      {tags.map((tag) => (
        <Tag key={tag} color="default" style={{ marginInlineEnd: 0 }}>{tag}</Tag>
      ))}
    </Space>
  );
}

function Stat({ label, value, color }: { label: string; value: number; color?: string }) {
  return (
    <Card size="small" styles={{ body: { padding: "12px 16px" } }}>
      <Text type="secondary" style={{ fontSize: 12 }}>{label}</Text>
      <div style={{ fontSize: 26, fontWeight: 700, color }}>{value}</div>
    </Card>
  );
}

function UsersRolesContent() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getRoles({ signal }), []);
  const [search, setSearch] = useState("");
  const roles = data?.roles ?? [];
  const query = search.trim().toLowerCase();
  const filtered = useMemo(
    () => roles.filter((role) => !query || role.name.toLowerCase().includes(query)),
    [query, roles],
  );
  const loginRoles = roles.filter((role) => role.canLogin);
  const admins = loginRoles.filter((role) => role.effectiveRole === "admin");
  const operators = loginRoles.filter((role) => role.effectiveRole === "operator");
  const selfs = loginRoles.filter((role) => role.effectiveRole === "self");
  const basics = loginRoles.filter((role) => role.effectiveRole === "basic");

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>Users &amp; Roles</Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        <Text type="secondary">Admin-only view</Text>
      </Space>
      <ErrorAlert error={error} />

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="UI permission is derived from Cloudberry database role membership"
        description={
          <div>
            <Paragraph style={{ marginBottom: 8 }}>
              Superusers are Admin. Members of <code>admin_roles</code> are Admin; members of{" "}
              <code>operator_roles</code> are Operator; all other login roles get{" "}
              <code>default_role</code>: Basic (read-only), or Self (only their own queries and sessions).
              With Self, members of <code>basic_roles</code> are still Basic.
              This page is a read-only overview — change role membership in the database, or edit{" "}
              the <code>auth</code> section of the config and restart.
            </Paragraph>
            <Space wrap size={[6, 4]}>
              <Text type="secondary">admin_roles:</Text>
              {(data?.adminRoles ?? []).length === 0
                ? <Text type="secondary">—</Text>
                : data?.adminRoles.map((name) => <Tag key={name} color="gold">{name}</Tag>)}
              <Text type="secondary">operator_roles:</Text>
              {(data?.operatorRoles ?? []).length === 0
                ? <Text type="secondary">—</Text>
                : data?.operatorRoles.map((name) => <Tag key={name} color="blue">{name}</Tag>)}
              <Text type="secondary">default_role:</Text>
              <Tag>{data?.defaultRole || "basic"}</Tag>
              {(data?.basicRoles ?? []).length > 0 && (
                <>
                  <Text type="secondary">basic_roles:</Text>
                  {data?.basicRoles?.map((name) => <Tag key={name}>{name}</Tag>)}
                </>
              )}
            </Space>
          </div>
        }
      />

      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
        <Stat label="Database roles" value={roles.length} />
        <Stat label="Can login" value={loginRoles.length} />
        <Stat label="Admin" value={admins.length} color="#d4a95a" />
        <Stat label="Operator" value={operators.length} color="#c2410c" />
        <Stat label="Basic (read-only)" value={basics.length} />
        {selfs.length > 0 && <Stat label="Self (own work only)" value={selfs.length} />}
      </div>

      <Card>
        <div style={{ display: "flex", gap: 12, alignItems: "center", flexWrap: "wrap", marginBottom: 12 }}>
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="Search role name"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            style={{ width: 280 }}
          />
          <Text type="secondary" style={{ fontSize: 12 }}>
            shown {filtered.length} of {roles.length} non-system roles
          </Text>
        </div>
        <Table
          size="small"
          dataSource={filtered}
          loading={loading}
          rowKey="name"
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
          scroll={{ x: 1000 }}
          columns={[
            {
              title: "Role",
              dataIndex: "name",
              key: "name",
              width: 180,
              render: (name: string) => <Text strong className="mono">{name}</Text>,
            },
            {
              title: "Login",
              dataIndex: "canLogin",
              key: "canLogin",
              width: 100,
              render: (canLogin: boolean) => <Tag color={canLogin ? "green" : "default"}>{canLogin ? "Yes" : "No"}</Tag>,
            },
            {
              title: "UI permission",
              dataIndex: "effectiveRole",
              key: "effectiveRole",
              width: 130,
              render: (role: string, record: DatabaseRoleInfo) =>
                record.canLogin
                  ? <Tag color={permissionColor(role)}>{role}</Tag>
                  : <Text type="secondary">—</Text>,
            },
            {
              title: "Basis",
              dataIndex: "roleSource",
              key: "roleSource",
              width: 150,
              render: (source: string, record: DatabaseRoleInfo) =>
                record.canLogin ? <Tag>{sourceLabel(source)}</Tag> : <Text type="secondary">group role</Text>,
            },
            {
              title: "Attributes",
              key: "attributes",
              width: 270,
              render: (_: unknown, record: DatabaseRoleInfo) => <Attributes role={record} />,
            },
            {
              title: "Member of",
              dataIndex: "memberOf",
              key: "memberOf",
              width: 220,
              render: (memberOf: string[]) => memberOf.length === 0
                ? <Text type="secondary">—</Text>
                : memberOf.join(", "),
            },
            {
              title: "Valid until",
              dataIndex: "validUntil",
              key: "validUntil",
              width: 170,
              render: (validUntil?: string) => validUntil
                ? <span className="mono">{new Date(validUntil).toLocaleString()}</span>
                : <Text type="secondary">never</Text>,
            },
          ]}
        />
      </Card>
    </div>
  );
}

export default function UsersRolesPage() {
  return <UsersRolesContent />;
}
