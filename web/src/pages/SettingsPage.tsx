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

import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { Alert, Button, Card, Space, Spin, Typography } from "antd";
import {
  CodeOutlined,
  InfoCircleOutlined,
  MonitorOutlined,
  ReloadOutlined,
  SafetyOutlined,
} from "@ant-design/icons";
import { getSettings, type SettingsResponse } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { useTheme } from "../contexts/ThemeContext";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { getColors } from "../theme";
import { formatDuration as formatDurationShared } from "../format";

const formatDuration = (seconds: number) => formatDurationShared(seconds, { decimals: 2 });

const { Title, Text } = Typography;

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return "—";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const parts: string[] = [];
  if (days) parts.push(`${days}d`);
  if (hours) parts.push(`${hours}h`);
  if (minutes) parts.push(`${minutes}m`);
  if (parts.length === 0) parts.push(`${Math.floor(seconds)}s`);
  return parts.join(" ");
}

function formatTimestamp(value: string | undefined): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function listener(address: string, port: number): string {
  if (!port) return "disabled";
  return address ? `${address}:${port}` : `:${port}`;
}

function EnabledState({ enabled, onText = "Enabled", offText = "Disabled" }: {
  enabled: boolean;
  onText?: string;
  offText?: string;
}) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const tone = enabled ? colors.green : colors.textSecondary;
  return (
    <span className="settings-state" style={{ color: tone }}>
      <span className="settings-state-dot" style={{ background: tone }} />
      {enabled ? onText : offText}
    </span>
  );
}

function RoleList({ roles }: { roles: string[] }) {
  if (roles.length === 0) return <span style={{ color: "var(--cc-text-secondary)" }}>—</span>;
  return (
    <span className="settings-role-list">
      {roles.map((role) => <code key={role} className="settings-code-chip">{role}</code>)}
    </span>
  );
}

function SettingsField({ label, value, hint }: { label: string; value: ReactNode; hint?: ReactNode }) {
  return (
    <div className="settings-field">
      <div className="settings-field-label">{label}</div>
      <div className="settings-field-value">{value}</div>
      {hint && <div className="settings-field-hint">{hint}</div>}
    </div>
  );
}

function DefinitionList({ rows }: { rows: Array<{ label: string; value: ReactNode }> }) {
  return (
    <div className="settings-definition-list">
      {rows.map((row) => (
        <div key={row.label} className="settings-definition-row">
          <span className="settings-definition-label">{row.label}</span>
          <span className="settings-definition-value">{row.value}</span>
        </div>
      ))}
    </div>
  );
}

function SettingsContent({ data }: { data: SettingsResponse }) {
  const { instance, security, monitoring, sqlEditor } = data;
  const build = instance.build;
  const shortRevision = build.revision ? build.revision.slice(0, 12) : "—";

  const accessRows = [
    { label: "Authentication", value: <EnabledState enabled={security.authEnabled} /> },
    ...(security.signInMethods.length > 0
      ? [{ label: "Sign-in methods", value: security.signInMethods.join(", ") }]
      : []),
    { label: "Session TTL", value: formatDuration(security.sessionTtlSeconds) },
    { label: "Admin roles", value: <RoleList roles={security.adminRoles} /> },
    { label: "Operator roles", value: <RoleList roles={security.operatorRoles} /> },
    { label: "Default role", value: security.defaultRole },
    ...(security.basicRoles.length > 0
      ? [{ label: "Basic roles", value: <RoleList roles={security.basicRoles} /> }]
      : []),
    { label: "Audit log buffer", value: `${security.auditLogLimit.toLocaleString()} entries` },
    { label: "UI TLS", value: <EnabledState enabled={security.uiTlsEnabled} /> },
    {
      label: "gRPC TLS",
      value: (
        <>
          <EnabledState enabled={security.grpcTlsEnabled} />
          {security.grpcTlsEnabled && (
            <span className="settings-inline-note">· {security.grpcClientCertRequired ? "mTLS required" : "server TLS"}</span>
          )}
        </>
      ),
    },
    { label: "CSV TLS", value: <EnabledState enabled={security.csvTlsEnabled} /> },
  ];

  const monitoringRows = [
    {
      label: "Plan node progress",
      value: <EnabledState enabled={monitoring.planNodeProgressEnabled} />,
    },
    {
      label: "Procfs collection",
      value: (
        <>
          <EnabledState enabled={monitoring.procfsEnabled} />
          <span className="settings-inline-note">
            · {formatDuration(monitoring.procfsRefreshSeconds)} sampling · {formatDuration(monitoring.procfsRetentionSeconds)} retained
          </span>
        </>
      ),
    },
    { label: "Session refresh", value: formatDuration(monitoring.sessionRefreshSeconds) },
    { label: "Query refresh", value: formatDuration(monitoring.queriesRefreshSeconds) },
    {
      label: "Alerts",
      value: (
        <>
          <EnabledState enabled={monitoring.alertsEnabled} />
          <span className="settings-inline-note">
            · {monitoring.enabledAlertRuleCount} of {monitoring.alertRuleCount} rules enabled
          </span>
        </>
      ),
    },
    { label: "Alert evaluation", value: formatDuration(monitoring.alertEvaluationSeconds) },
    { label: "Alert history limit", value: `${monitoring.alertHistoryLimit.toLocaleString()} entries` },
    {
      label: "Probe queries",
      value: (
        <>
          <EnabledState enabled={monitoring.probesEnabled} />
          <span className="settings-inline-note">
            · every {formatDuration(monitoring.probeIntervalSeconds)} · own SQL {monitoring.probeCustomSql ? "allowed" : "off"}
          </span>
        </>
      ),
    },
    {
      label: "Workload rules",
      value: (
        <>
          <EnabledState enabled={monitoring.workloadRulesEnabled} />
          <span className="settings-inline-note">
            · {monitoring.workloadRuleEnabledCount} of {monitoring.workloadRuleCount} enabled · {monitoring.workloadRuleDryRunCount} dry-run · {monitoring.workloadRuleEnforceCount} enforce
          </span>
        </>
      ),
    },
    { label: "Workload evaluation", value: formatDuration(monitoring.workloadRuleEvaluationSeconds) },
    { label: "Workload history limit", value: `${monitoring.workloadRuleHistoryLimit.toLocaleString()} entries` },
  ];

  return (
    <>
      <Card
        size="small"
        style={{ marginBottom: 12 }}
        title={<Space size={8}><InfoCircleOutlined />Instance</Space>}
        extra={<Text type="secondary" style={{ fontSize: 11 }}>snapshot {formatTimestamp(data.generatedAt)}</Text>}
      >
        <div className="settings-fields">
          <SettingsField label="Cluster ID" value={<span className="mono">{instance.clusterId || "—"}</span>} />
          <SettingsField label="Role" value={instance.role || "—"} />
          <SettingsField label="Uptime" value={formatUptime(instance.uptimeSeconds)} />
          <SettingsField
            label="Version"
            value={<span className="mono">{build.version || "—"}</span>}
            hint={build.vcsModified ? "working tree modified" : undefined}
          />
          <SettingsField
            label="Revision"
            value={<span className="mono" title={build.revision}>{shortRevision}</span>}
          />
          <SettingsField label="Build time" value={formatTimestamp(build.buildTime)} />
          <SettingsField label="Go version" value={<span className="mono">{build.goVersion}</span>} />
          <SettingsField label="UI listener" value={<span className="mono">{listener(instance.uiListenAddress, instance.uiPort)}</span>} />
          <SettingsField label="gRPC listener" value={<span className="mono">{listener(instance.grpcListenAddress, instance.grpcPort)}</span>} />
          <SettingsField label="CSV listener" value={<span className="mono">{listener(instance.csvListenAddress, instance.csvPort)}</span>} />
        </div>
      </Card>

      <div className="settings-two-col">
        <Card size="small" title={<Space size={8}><SafetyOutlined />Access &amp; security</Space>}>
          <DefinitionList rows={accessRows} />
          <div className="settings-card-links">
            <Link to="/users">Users &amp; Roles →</Link>
            <Link to="/audit-log">Audit Log →</Link>
          </div>
        </Card>
        <Card size="small" title={<Space size={8}><MonitorOutlined />Monitoring &amp; alerting</Space>}>
          <DefinitionList rows={monitoringRows} />
          <div className="settings-card-links">
            <Link to="/alerts">Alerts →</Link>
            <Link to="/workload-rules">Workload Rules →</Link>
          </div>
        </Card>
      </div>

      <div className="settings-two-col">
        <Card
          size="small"
          title={<Space size={8}><CodeOutlined />SQL Editor</Space>}
          extra={<Link to="/sql-editor">Open SQL Editor →</Link>}
        >
          <DefinitionList
            rows={[
              { label: "SQL Editor", value: <EnabledState enabled={sqlEditor.enabled} /> },
              { label: "Max rows", value: sqlEditor.maxRows.toLocaleString() },
              { label: "Statement timeout", value: formatDuration(sqlEditor.statementTimeoutSeconds) },
              { label: "History limit", value: sqlEditor.historyLimit.toLocaleString() },
              { label: "Allowed roles", value: <RoleList roles={sqlEditor.allowedRoles} /> },
              { label: "Write roles", value: <RoleList roles={sqlEditor.writeRoles} /> },
            ]}
          />
        </Card>
        <Card size="small" title={<Space size={8}><InfoCircleOutlined />About</Space>}>
          <div className="settings-about">
            <span>Apache Cloudberry Command Center</span>
            <a href="https://cloudberry.apache.org/" target="_blank" rel="noreferrer">Cloudberry website ↗</a>
            <a href="https://github.com/apache/cloudberry-command-center" target="_blank" rel="noreferrer">GitHub ↗</a>
          </div>
        </Card>
      </div>
    </>
  );
}

export default function SettingsPage() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getSettings({ signal }), []);
  useLiveRefresh(refresh);

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 12 }}>
        <Title level={3} style={{ margin: 0 }}>Command Center Settings</Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        <Text type="secondary">Admin-only · read-only</Text>
      </Space>
      <ErrorAlert error={error} />

      <Alert
        type="info"
        showIcon
        message="Read-only effective configuration"
        description="Values are loaded from the running coordinator's cloudberry-command-center.yaml. Edit the file and restart the service to change them. Alert rules and recommendation limits can be changed on their own pages. Secrets, passwords and certificate paths are not shown."
        style={{ marginBottom: 12 }}
      />

      {data ? (
        <Spin spinning={loading}>
          <SettingsContent data={data} />
        </Spin>
      ) : loading ? (
        <div style={{ display: "flex", justifyContent: "center", padding: 32 }}>
          <Spin size="large" />
        </div>
      ) : null}
    </div>
  );
}
