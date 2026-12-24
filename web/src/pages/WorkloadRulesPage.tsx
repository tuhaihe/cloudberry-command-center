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

import { useCallback, useRef, useState, type ChangeEvent, type ReactNode } from "react";
import { Alert, Button, Card, Modal, Select, Space, Switch, Table, Tabs, Tag, Tooltip, Typography, message } from "antd";
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
  ExperimentOutlined,
  PlusOutlined,
  ReloadOutlined,
  UploadOutlined,
} from "@ant-design/icons";
import { Link, useSearchParams } from "react-router-dom";
import {
  deleteWorkloadRule,
  getWorkloadRules,
  importWorkloadRules,
  reorderWorkloadRules,
  saveWorkloadRule,
  type WorkloadRuleEvent,
  type WorkloadRuleInput,
  type WorkloadRulesResponse,
  type WorkloadRuleView,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { saveFile } from "../components/ExportButton";
import { formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import WorkloadRuleDrawer, { confirmActing } from "./WorkloadRuleDrawer";
import WorkloadRuleTest from "./WorkloadRuleTest";
import {
  CONDITIONS,
  RESULTS,
  actionText,
  acts,
  conditionText,
  copyName,
  exportRules,
  filterTexts,
  formatConditionValue,
  moveId,
  parseImport,
  toInput,
} from "./workloadRules";
import AssignmentRulesTab from "./AssignmentRulesTab";

const { Title, Text } = Typography;

const NEW_RULE: WorkloadRuleInput = {
  name: "",
  enabled: true,
  conditions: [{ type: "query_duration_seconds", threshold: 3600 }],
  forSeconds: 0,
  action: "terminate_query",
  enforce: false,
};

function Stat({ label, value, color }: { label: string; value?: number; color?: string }) {
  return (
    <Card size="small" styles={{ body: { padding: "12px 16px" } }}>
      <Text type="secondary" style={{ fontSize: 12 }}>{label}</Text>
      <div style={{ fontSize: 24, fontWeight: 700, color }}>{value?.toLocaleString() ?? "–"}</div>
    </Card>
  );
}

function ModeTag({ rule }: { rule: WorkloadRuleView }) {
  if (!rule.enabled) return <Tag>Off</Tag>;
  if (rule.action === "log") return <Tag color="blue">Records</Tag>;
  return rule.enforce ? <Tag color="orange">Acts</Tag> : <Tag color="blue">Dry run</Tag>;
}

function LastCheck({ data }: { data: WorkloadRulesResponse }) {
  const check = data.lastCheck;
  if (!data.enabled) return null;
  if (check?.error) {
    return (
      <Alert
        type="error"
        showIcon
        style={{ marginBottom: 16 }}
        message="The last check failed"
        description={`${new Date(check.time).toLocaleTimeString()}: ${check.error}`}
      />
    );
  }
  return (
    <>
      {check && check.deferred > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message={`${check.deferred} ${check.deferred === 1 ? "action waits" : "actions wait"} for the next check`}
          description={`One check does at most ${data.maxActionsPerCycle} actions (workload_rules.max_actions_per_cycle).`}
        />
      )}
    </>
  );
}

function RulesTab({ data, refresh }: { data: WorkloadRulesResponse; refresh: () => void }) {
  const canAdmin = useCan("admin");
  const [editing, setEditing] = useState<{ rule: WorkloadRuleInput; version: number } | null>(null);
  const [testing, setTesting] = useState<WorkloadRuleView | null>(null);
  const [busy, setBusy] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const editable = canAdmin && !data.readOnlyReason && !busy;
  const why = canAdmin ? data.readOnlyReason : "Admin role required";
  const { version, rules } = data;
  const uiIds = rules.filter((rule) => rule.source === "ui").map((rule) => rule.id);

  const change = async (action: () => Promise<unknown>, done: string) => {
    setBusy(true);
    try {
      await action();
      message.success(done);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err), 6);
    } finally {
      setBusy(false);
      refresh();
    }
  };

  const toggle = (rule: WorkloadRuleView, enabled: boolean) => {
    const next = { ...toInput(rule), enabled };
    const run = () => change(() => saveWorkloadRule(version, next), enabled ? "Rule enabled" : "Rule disabled");
    if (acts(next)) confirmActing(next, run);
    else void run();
  };

  const importFile = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = ""; // so that the same file can be chosen again
    if (!file) return;
    try {
      const imported = parseImport(await file.text());
      Modal.confirm({
        title: `Import ${imported.length} ${imported.length === 1 ? "rule" : "rules"}?`,
        content: "They are added after the present rules and start as dry runs. No present rule is changed.",
        okText: "Import",
        onOk: () => change(() => importWorkloadRules(version, imported), "Rules imported as dry runs"),
      });
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err), 6);
    }
  };

  const testedRule = useCallback(() => toInput(testing ?? NEW_RULE), [testing]);

  const columns = [
    { title: "#", key: "order", width: 40, render: (_: unknown, _rule: WorkloadRuleView, index: number) => index + 1 },
    {
      title: "Rule",
      key: "name",
      width: 165,
      render: (_: unknown, rule: WorkloadRuleView) => (
        <div>
          <Text strong>{rule.name}</Text>
          <div>
            <Tooltip
              title={
                rule.source === "file"
                  ? "Set in cloudberry-command-center.yaml. Change it there and restart, or copy it."
                  : rule.updatedAt && `Changed ${new Date(rule.updatedAt).toLocaleString()}${rule.updatedBy ? ` by ${rule.updatedBy}` : ""}`
              }
            >
              <Text type="secondary" style={{ fontSize: 12 }}>{rule.source === "file" ? "From config file" : "Created here"}</Text>
            </Tooltip>
          </div>
        </div>
      ),
    },
    {
      title: "When",
      key: "when",
      width: 175,
      render: (_: unknown, rule: WorkloadRuleView) => (
        <div>
          {rule.conditions.map((condition) => <div key={condition.type}>{conditionText(condition)}</div>)}
          {rule.forSeconds > 0 && <Text type="secondary" style={{ fontSize: 12 }}>held for {formatDuration(rule.forSeconds)}</Text>}
        </div>
      ),
    },
    {
      title: "For",
      key: "for",
      width: 170,
      render: (_: unknown, rule: WorkloadRuleView) => {
        const texts = filterTexts(rule);
        return texts.length === 0
          ? <Text type="secondary">all sessions</Text>
          : texts.map((text) => <div key={text} style={{ overflowWrap: "anywhere" }}>{text}</div>);
      },
    },
    { title: "Action", key: "action", width: 130, render: (_: unknown, rule: WorkloadRuleView) => actionText(rule) },
    {
      title: "Mode",
      key: "mode",
      width: 90,
      render: (_: unknown, rule: WorkloadRuleView) => (
        <Space direction="vertical" size={4}>
          <ModeTag rule={rule} />
          {rule.source === "ui" && (
            <Tooltip title={why}>
              <Switch
                size="small"
                aria-label={`Enable ${rule.name}`}
                checked={rule.enabled}
                disabled={!editable}
                onChange={(enabled) => toggle(rule, enabled)}
              />
            </Tooltip>
          )}
        </Space>
      ),
    },
    ...(canAdmin ? [{
      title: "",
      key: "actions",
      width: 200,
      render: (_: unknown, rule: WorkloadRuleView) => {
        const position = uiIds.indexOf(rule.id);
        const button = (label: string, icon: ReactNode, onClick: () => void, disabled = !editable, danger = false) => (
          <Tooltip title={label}>
            <Button size="small" icon={icon} danger={danger} aria-label={`${label}: ${rule.name}`} disabled={disabled} onClick={onClick} />
          </Tooltip>
        );
        const move = (step: number) =>
          void change(() => reorderWorkloadRules(version, moveId(uiIds, rule.id, step)), "Order changed");
        return (
          <Space size={4}>
            {button("Test", <ExperimentOutlined />, () => setTesting(rule), false)}
            {button(
              "Copy",
              <CopyOutlined />,
              () => setEditing({
                version,
                rule: { ...toInput(rule), id: undefined, enforce: false, name: copyName(rule.name, rules.map((item) => item.name)) },
              }),
            )}
            {rule.source === "ui" && (
              <>
                {button("Edit", <EditOutlined />, () => setEditing({ version, rule: toInput(rule) }))}
                {button("Move up", <ArrowUpOutlined />, () => move(-1), !editable || position === 0)}
                {button("Move down", <ArrowDownOutlined />, () => move(1), !editable || position === uiIds.length - 1)}
                {button("Delete", <DeleteOutlined />, () => Modal.confirm({
                  title: `Delete "${rule.name}"?`,
                  content: "What the rule did stays in the history.",
                  okText: "Delete",
                  okType: "danger",
                  onOk: () => change(() => deleteWorkloadRule(version, rule.id), "Rule deleted"),
                }), !editable, true)}
              </>
            )}
          </Space>
        );
      },
    }] : []),
  ];

  return (
    <>
      <Space wrap style={{ marginBottom: 12 }}>
        <Tooltip title={why}>
          <Button type="primary" icon={<PlusOutlined />} disabled={!editable} onClick={() => setEditing({ version, rule: NEW_RULE })}>
            New rule
          </Button>
        </Tooltip>
        <Tooltip title={why}>
          <Button icon={<UploadOutlined />} disabled={!editable} onClick={() => fileInput.current?.click()}>Import</Button>
        </Tooltip>
        <input ref={fileInput} type="file" accept=".json,application/json" hidden onChange={(event) => void importFile(event)} />
        <Button
          icon={<DownloadOutlined />}
          disabled={rules.length === 0}
          onClick={() => saveFile(new Blob([exportRules(rules)], { type: "application/json" }), "workload-rules.json")}
        >
          Export
        </Button>
      </Space>
      {canAdmin && data.readOnlyReason && (
        <Alert type="warning" showIcon style={{ marginBottom: 12 }} message="Rules cannot be edited here" description={data.readOnlyReason} />
      )}
      <div style={{ marginBottom: 12 }}>
        <Text type="secondary">
          Rules are checked from top to bottom. The first acting rule that matches a query acts, and a query gets one action at most.
          Dry runs only record, and stop no other rule.
        </Text>
      </div>
      <Table<WorkloadRuleView>
        size="small"
        dataSource={rules}
        rowKey="id"
        pagination={false}
        scroll={{ x: canAdmin ? 970 : 770 }}
        locale={{ emptyText: canAdmin ? "No rules yet. Create one, or import a file." : "No rules yet" }}
        columns={columns}
      />
      {editing && (
        <WorkloadRuleDrawer
          rule={editing.rule}
          version={editing.version}
          latestVersion={version}
          onClose={() => setEditing(null)}
          refresh={refresh}
        />
      )}
      <Modal
        open={testing !== null}
        title={`Test "${testing?.name ?? ""}"`}
        width={640}
        footer={null}
        destroyOnClose
        onCancel={() => setTesting(null)}
      >
        {testing && <WorkloadRuleTest ruleOf={testedRule} autoRun />}
      </Modal>
    </>
  );
}

function HistoryTab({ data }: { data: WorkloadRulesResponse }) {
  const [params, setParams] = useSearchParams();
  const ruleId = params.get("rule") ?? undefined;
  const result = params.get("result") ?? undefined;
  const setFilter = (key: string, value?: string) =>
    setParams((previous) => {
      const next = new URLSearchParams(previous);
      if (value) next.set(key, value);
      else next.delete(key);
      return next;
    }, { replace: true });

  // Rules that are gone are still in the history.
  const names = new Map(data.history.map((event) => [event.ruleId, event.ruleName]));
  for (const rule of data.rules) names.set(rule.id, rule.name);
  const events = data.history.filter((event) =>
    (!ruleId || event.ruleId === ruleId) && (!result || event.result === result));

  return (
    <>
      <Space wrap style={{ marginBottom: 12 }}>
        <Select
          aria-label="Rule"
          allowClear
          placeholder="All rules"
          style={{ width: 240 }}
          value={ruleId}
          options={[...names].map(([value, label]) => ({ value, label }))}
          onChange={(value?: string) => setFilter("rule", value)}
        />
        <Select
          aria-label="Result"
          allowClear
          placeholder="All results"
          style={{ width: 160 }}
          value={result}
          options={Object.entries(RESULTS).map(([value, { label }]) => ({ value, label }))}
          onChange={(value?: string) => setFilter("result", value)}
        />
      </Space>
      <Table<WorkloadRuleEvent>
        size="small"
        dataSource={events}
        rowKey="id"
        pagination={{ defaultPageSize: 20, hideOnSinglePage: true }}
        scroll={{ x: 1100 }}
        locale={{ emptyText: data.history.length > 0 ? "No entry matches the filters" : "No rule has matched yet" }}
        columns={[
          {
            title: "Time", dataIndex: "time", key: "time", width: 170,
            render: (value: string) => <span className="mono" style={{ fontSize: 12 }}>{new Date(value).toLocaleString()}</span>,
          },
          { title: "Rule", dataIndex: "ruleName", key: "ruleName", width: 180 },
          {
            title: "Query or session", key: "target", width: 300,
            render: (_: unknown, event) => (
              <div>
                {event.ssid && event.ccnt
                  ? <Link to={`/query/${event.ssid}/${event.ccnt}`} className="mono">query {event.ssid}/{event.ccnt}</Link>
                  : event.sessId
                    ? <Link to={`/session/${event.sessId}`} className="mono">session {event.sessId}</Link>
                    : "–"}
                {" "}<Text type="secondary" style={{ fontSize: 12 }}>{[event.user, event.database].filter(Boolean).join(" · ")}</Text>
                {event.queryText && (
                  <Typography.Paragraph
                    type="secondary" className="mono" style={{ fontSize: 12, margin: 0 }}
                    ellipsis={{ rows: 2, tooltip: event.queryText.slice(0, 500) }}
                  >
                    {event.queryText}
                  </Typography.Paragraph>
                )}
              </div>
            ),
          },
          {
            title: "Seen", key: "seen", width: 210,
            render: (_: unknown, event) => (event.conditions ?? []).map((item) => (
              <div key={item.type}>
                {CONDITIONS[item.type]?.label ?? item.type} {formatConditionValue(item.type, item.value)}{" "}
                <Text type="secondary" style={{ fontSize: 12 }}>(limit {formatConditionValue(item.type, item.threshold)})</Text>
              </div>
            )),
          },
          { title: "Action", key: "action", width: 170, render: (_: unknown, event) => actionText(event) },
          {
            title: "Result", key: "result", width: 200,
            render: (_: unknown, event) => (
              <div>
                <Tag color={RESULTS[event.result]?.color}>{RESULTS[event.result]?.label ?? event.result}</Tag>
                {event.error && <div><Text type={event.result === "error" ? "danger" : "secondary"} style={{ fontSize: 12 }}>{event.error}</Text></div>}
              </div>
            ),
          },
        ]}
      />
    </>
  );
}

const TABS = ["rules", "history", "assignment"];

export default function WorkloadRulesPage() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getWorkloadRules({ signal }), []);
  useLiveRefresh(refresh);
  const [params, setParams] = useSearchParams();
  const summary = data?.summary;
  const check = data?.lastCheck;
  const tab = TABS.find((key) => key === params.get("tab")) ?? "rules";

  const status = (
    <>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {data?.enabled && (
          <Text type="secondary">
            Checked every {formatDuration(data.evaluationIntervalSeconds)}
            {check && !check.error && `. Last check ${new Date(check.time).toLocaleTimeString()}: ${check.sessions.toLocaleString()} sessions in ${check.durationMs} ms`}
          </Text>
        )}
      </Space>
      <ErrorAlert error={error} />
      {data && !data.enabled && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Workload rules are off"
          description="No rule is checked. Set workload_rules.enabled: true in the config file and restart."
        />
      )}
      {data && <LastCheck data={data} />}
    </>
  );
  const notLoaded = !loading && <Text type="secondary">The rules could not be loaded.</Text>;

  return (
    <div>
      <Title level={3} style={{ marginTop: 0 }}>Workload Rules</Title>
      <Tabs
        activeKey={tab}
        onChange={(key) => setParams(key === "rules" ? {} : { tab: key }, { replace: true })}
        destroyInactiveTabPane
        items={[
          {
            key: "rules",
            label: `Rules${data ? ` (${data.rules.length})` : ""}`,
            children: (
              <>
                {status}
                <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
                  <Stat label="Rules" value={summary?.total} />
                  <Stat label="Enabled" value={summary?.enabled} />
                  <Stat label="Only record" value={summary?.dryRun} />
                  <Stat label="Act" value={summary?.enforce} />
                  <Stat label="History entries" value={summary?.events} />
                  <Stat label="Failed actions" value={summary?.errors} color={summary?.errors ? "#cf6b6b" : undefined} />
                </div>
                <Card loading={loading}>{data ? <RulesTab data={data} refresh={refresh} /> : notLoaded}</Card>
              </>
            ),
          },
          {
            key: "history",
            label: `History${data ? ` (${data.history.length})` : ""}`,
            children: (
              <>
                {status}
                <Card loading={loading}>{data ? <HistoryTab data={data} /> : notLoaded}</Card>
              </>
            ),
          },
          { key: "assignment", label: "Resource group assignment", children: <AssignmentRulesTab /> },
        ]}
      />
    </div>
  );
}
