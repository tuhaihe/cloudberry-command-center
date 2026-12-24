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

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Alert, Button, Card, Form, Input, Modal, Select, Space, Switch, Table, Tag, Tooltip, Typography, message } from "antd";
import { ArrowDownOutlined, ArrowUpOutlined, DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import {
  checkAssignment,
  getAssignment,
  saveAssignment,
  type AssignmentCheck,
  type AssignmentResponse,
  type AssignmentRule,
} from "../api/client";
import { describeCheck, describeConditions, moveRule, sameRule, splitTags, tagsProblem, withRule } from "../assignmentRules";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import ErrorAlert from "../components/ErrorAlert";

const { Text } = Typography;

const EMPTY_RULE: AssignmentRule = { name: "", group: "", role: "", database: "", application: "", tags: "", enabled: true };

const toError = (err: unknown) => (err instanceof Error ? err : new Error(String(err)));
const options = (names: string[] = []) => names.map((name) => ({ value: name, label: name }));

/** What to do when the extension cannot be used, or null when it can. */
function setupHint(data: AssignmentResponse): { message: string; description: ReactNode } | null {
  if (!data.supported) {
    return {
      message: "This cluster does not use resource groups",
      description: `Assignment rules choose a resource group. They need gp_resource_manager = group or group-v2; it is ${data.mode} now.`,
    };
  }
  switch (data.status) {
    case "not_available":
      return {
        message: "The extension query_assignment is not installed",
        description: "Build it from extensions/query_assignment and install it on all hosts of the cluster. Its README has the steps.",
      };
    case "not_loaded":
      return {
        message: "The extension query_assignment is not loaded",
        description: "Add query_assignment to shared_preload_libraries with gpconfig, keep the libraries that are there, and restart the database.",
      };
    case "not_created":
      return {
        message: "The extension query_assignment is not created",
        description: <>Run <Text code>CREATE EXTENSION query_assignment;</Text> in the database {data.database}.</>,
      };
    default:
      return null;
  }
}

function RuleModal({ rule, data, onSave, onClose }: {
  /** The rule to change, or null for a new one. */
  rule: AssignmentRule | null;
  data: AssignmentResponse;
  onSave: (rule: AssignmentRule) => Promise<void>;
  onClose: () => void;
}) {
  const [form] = Form.useForm<AssignmentRule>();
  const values = Form.useWatch([], form) as Partial<AssignmentRule> | undefined;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const draft = { ...EMPTY_RULE, ...values };

  const save = async () => {
    const valid = await form.validateFields().catch(() => null);
    if (!valid) return;
    // After a conflict the list is newer than this form.
    if (rule && !sameRule(rule, data.rules?.find((item) => item.name === rule.name))) {
      setError(new Error("Someone else changed or deleted this rule. Close the form and open the rule again."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      // A cleared Select gives undefined.
      const text = (value?: string) => value?.trim() ?? "";
      await onSave({
        name: text(valid.name), group: text(valid.group), role: text(valid.role), database: text(valid.database),
        application: text(valid.application), tags: text(valid.tags), enabled: rule?.enabled ?? true,
      });
    } catch (err) {
      setError(toError(err));
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      title={rule ? `Edit rule ${rule.name}` : "Add assignment rule"}
      okText="Save"
      confirmLoading={busy}
      onOk={() => void save()}
      onCancel={onClose}
      maskClosable={false}
      afterOpenChange={(open) => { if (open) form.getFieldInstance("name")?.focus(); }}
    >
      <ErrorAlert error={error} />
      <Form form={form} name="assignment-rule" layout="vertical" initialValues={rule ?? EMPTY_RULE} disabled={busy}>
        <Form.Item
          name="name"
          label="Name"
          rules={[
            { required: true, whitespace: true, message: "Enter a name" },
            {
              validator: async (_, value?: string) => {
                const name = value?.trim();
                if (name !== rule?.name && data.rules?.some((item) => item.name === name)) throw new Error("Another rule has this name");
              },
            },
          ]}
        >
          <Input maxLength={63} />
        </Form.Item>
        <Form.Item name="role" label="Role" extra="Superusers are only matched by a rule that names their role.">
          <Select showSearch allowClear options={options(data.roles)} />
        </Form.Item>
        <Form.Item name="database" label="Database">
          <Select showSearch allowClear options={options(data.databases)} />
        </Form.Item>
        <Form.Item name="application" label="Application name" extra="Must be exactly the application_name of the session.">
          <Input maxLength={63} />
        </Form.Item>
        <Form.Item
          name="tags"
          label="Query tags"
          extra="name=value, separated by semicolons. The session must have all of them."
          rules={[{
            validator: async (_, value?: string) => {
              const problem = tagsProblem(value ?? "");
              if (problem) throw new Error(problem);
            },
          }]}
        >
          <Input maxLength={255} placeholder="app=etl; run=nightly" />
        </Form.Item>
        <Form.Item name="group" label="Resource group" rules={[{ required: true, message: "Select a resource group" }]}>
          <Select showSearch options={options(data.groups)} />
        </Form.Item>
      </Form>
      <Text type="secondary">
        Matches {describeConditions(draft)}. Applies from the next transaction of each session, unless an earlier rule matches.
      </Text>
    </Modal>
  );
}

function CheckCard({ data }: { data: AssignmentResponse }) {
  const [result, setResult] = useState<AssignmentCheck | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  // Counts up when an answer that is still on its way is no longer wanted.
  const request = useRef(0);

  const clear = () => {
    request.current++;
    setBusy(false);
    setError(null);
    setResult(null);
  };
  useEffect(clear, [data.ruleVersion]);

  const check = async (session: { role: string; database?: string; application?: string; tags?: string }) => {
    clear();
    setBusy(true);
    const current = request.current;
    try {
      const answer = await checkAssignment(session);
      if (current === request.current) setResult(answer);
    } catch (err) {
      if (current === request.current) setError(toError(err));
    } finally {
      if (current === request.current) setBusy(false);
    }
  };

  return (
    <Card title="Which group would a session get?" style={{ marginTop: 16 }}>
      <Form
        name="assignment-check"
        layout="inline"
        style={{ rowGap: 12 }}
        onFinish={(values) => void check(values)}
        onValuesChange={clear}
      >
        <Form.Item name="role" label="Role" rules={[{ required: true, message: "Select a role" }]}>
          <Select showSearch style={{ width: 180 }} options={options(data.roles)} />
        </Form.Item>
        <Form.Item name="database" label="Database">
          <Select showSearch allowClear style={{ width: 180 }} options={options(data.databases)} />
        </Form.Item>
        <Form.Item name="application" label="Application name">
          <Input style={{ width: 160 }} />
        </Form.Item>
        <Form.Item name="tags" label="Query tags">
          <Input style={{ width: 220 }} placeholder="app=etl; run=nightly" />
        </Form.Item>
        <Button htmlType="submit" loading={busy}>Check</Button>
      </Form>
      <div aria-live="polite" style={{ marginTop: result || error ? 16 : 0 }}>
        <ErrorAlert error={error} />
        {result && (
          <Alert
            showIcon
            type={result.fallback ? "warning" : "info"}
            message={<>Resource group <Text strong className="mono">{result.group || "unknown"}</Text></>}
            description={describeCheck(result)}
          />
        )}
      </div>
    </Card>
  );
}

export default function AssignmentRulesTab() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getAssignment({ signal }), []);
  const isAdmin = useCan("admin");
  const [editing, setEditing] = useState<{ rule: AssignmentRule | null } | null>(null);
  const [saving, setSaving] = useState(false);

  const hint = data && setupHint(data);
  const ready = data !== null && !hint;
  const rules = data?.rules ?? [];
  const canEdit = ready && isAdmin && !data.editReason;

  // The list is loaded again after an error too: someone else may have changed it.
  const save = async (next: AssignmentRule[], enabled = data?.enabled ?? true) => {
    setSaving(true);
    try {
      await saveAssignment(next, enabled, data?.ruleVersion ?? "");
      message.success("Saved. Sessions use the rules from their next transaction.");
    } finally {
      setSaving(false);
      refresh();
    }
  };
  const saveNow = (next: AssignmentRule[], enabled?: boolean) =>
    save(next, enabled).catch((err: unknown) => { message.error(toError(err).message); });

  const switchAll = (enabled: boolean) => Modal.confirm({
    title: enabled ? "Switch the assignment rules on?" : "Switch all assignment rules off?",
    content: enabled
      ? "New transactions get the resource group of the first rule that matches."
      : "New transactions run in the normal group of their role. The rules are kept. Running queries stay where they are.",
    okText: enabled ? "Switch on" : "Switch off",
    onOk: () => saveNow(rules, enabled),
  });

  const remove = (rule: AssignmentRule) => Modal.confirm({
    title: `Delete rule ${rule.name}?`,
    content: `Sessions with ${describeConditions(rule)} no longer go to ${rule.group} because of this rule.`,
    okText: "Delete",
    okType: "danger",
    onOk: () => saveNow(rules.filter((item) => item.name !== rule.name)),
  });

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {canEdit && <Button type="primary" icon={<PlusOutlined />} onClick={() => setEditing({ rule: null })}>Add rule</Button>}
        {ready && (
          <Space>
            <Switch
              aria-label="Use the assignment rules"
              checked={data.enabled}
              disabled={!canEdit || saving}
              checkedChildren="On"
              unCheckedChildren="Off"
              onChange={switchAll}
            />
            <Text type="secondary">extension version {data.version}</Text>
          </Space>
        )}
      </Space>
      <ErrorAlert error={error} />
      {hint && <Alert type="info" showIcon {...hint} />}

      {ready && (
        <>
          {!data.enabled && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 16 }}
              message="All assignment rules are off"
              description="Every transaction runs in the normal group of its role."
            />
          )}
          {!canEdit && (
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: 16 }}
              message="The rules are read-only here"
              description={isAdmin ? data.editReason : "Only administrators can change them."}
            />
          )}
          <Card title={`Assignment rules (${rules.length})`}>
            <Text type="secondary">
              The first rule that matches chooses the resource group before a transaction starts. If no rule matches, the
              normal group of the role is used.
            </Text>
            <Table<AssignmentRule>
              size="small"
              style={{ marginTop: 12 }}
              dataSource={rules}
              rowKey="name"
              pagination={false}
              scroll={{ x: 1000 }}
              locale={{ emptyText: "No assignment rules. Every transaction runs in the normal group of its role." }}
              columns={[
                { title: "Order", key: "order", width: 70, render: (_, __, index) => index + 1 },
                { title: "Rule", dataIndex: "name", width: 180, render: (name: string) => <Text strong>{name}</Text> },
                {
                  title: "State", dataIndex: "enabled", width: 90,
                  render: (enabled: boolean) => <Tag color={enabled ? "green" : "default"}>{enabled ? "On" : "Off"}</Tag>,
                },
                { title: "Role", dataIndex: "role", width: 130, render: (value: string) => value || <Text type="secondary">any</Text> },
                { title: "Database", dataIndex: "database", width: 130, render: (value: string) => value || <Text type="secondary">any</Text> },
                { title: "Application", dataIndex: "application", width: 130, render: (value: string) => value || <Text type="secondary">any</Text> },
                {
                  title: "Query tags", dataIndex: "tags", width: 160,
                  render: (tags: string) => {
                    const list = splitTags(tags);
                    return list.length
                      ? <Space wrap size={[4, 4]}>{list.map((tag) => <Tag key={tag} className="mono">{tag}</Tag>)}</Space>
                      : <Text type="secondary">any</Text>;
                  },
                },
                {
                  title: "Resource group", dataIndex: "group", width: 200,
                  render: (group: string) => (
                    <Space size={4}>
                      <span className="mono">{group}</span>
                      {!data.groups?.includes(group) && (
                        <Tooltip title="Sessions that match run in the normal group of their role."><Tag color="orange">cannot be used</Tag></Tooltip>
                      )}
                    </Space>
                  ),
                },
                ...(canEdit ? [{
                  title: "Actions", key: "actions", width: 230,
                  render: (_: unknown, rule: AssignmentRule, index: number) => (
                    <Space size={4}>
                      <Button size="small" aria-label={`Move ${rule.name} up`} icon={<ArrowUpOutlined />} disabled={saving || index === 0} onClick={() => void saveNow(moveRule(rules, index, -1))} />
                      <Button size="small" aria-label={`Move ${rule.name} down`} icon={<ArrowDownOutlined />} disabled={saving || index === rules.length - 1} onClick={() => void saveNow(moveRule(rules, index, 1))} />
                      <Button size="small" disabled={saving} onClick={() => void saveNow(withRule(rules, rule.name, { ...rule, enabled: !rule.enabled }))}>
                        {rule.enabled ? "Turn off" : "Turn on"}
                      </Button>
                      <Button size="small" aria-label={`Edit ${rule.name}`} icon={<EditOutlined />} disabled={saving} onClick={() => setEditing({ rule })} />
                      <Button size="small" danger aria-label={`Delete ${rule.name}`} icon={<DeleteOutlined />} disabled={saving} onClick={() => remove(rule)} />
                    </Space>
                  ),
                }] : []),
              ]}
            />
          </Card>
          <CheckCard data={data} />
        </>
      )}

      {editing && data && (
        <RuleModal
          rule={editing.rule}
          data={data}
          onClose={() => setEditing(null)}
          onSave={async (rule) => {
            await save(withRule(rules, editing.rule?.name ?? null, rule));
            setEditing(null);
          }}
        />
      )}
    </div>
  );
}
