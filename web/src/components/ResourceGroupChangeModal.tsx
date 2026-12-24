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
import { DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Select, Space, Table, Tag, Typography } from "antd";
import {
  applyResourceGroupChange,
  previewResourceGroupChange,
  type ResourceGroupAction,
  type ResourceGroupChange,
  type ResourceGroupChangeResult,
  type ResourceGroupInfo,
  type ResourceGroupIOLimit,
  type ResourceGroupPlan,
} from "../api/client";
import { useTheme } from "../contexts/ThemeContext";
import { describeOutcome, GROUP_SETTINGS, groupSettings, IO_LIMITS, ioLimitText, isSet } from "../resourceGroups";
import { getCodeBlockStyle } from "../theme";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

const STATUS_TAGS = {
  applied: { color: "green", text: "applied" },
  failed: { color: "red", text: "failed" },
  unknown: { color: "orange", text: "unknown" },
  not_run: { color: "default", text: "not run" },
};

/** What the user wants to change. The group is the one shown when the dialog opened. */
export type ResourceGroupTarget =
  | { action: "create" }
  | { action: "alter" | "drop"; group: ResourceGroupInfo }
  | { action: "assign-role"; group: ResourceGroupInfo; role?: string };

function titleOf(target: ResourceGroupTarget): string {
  switch (target.action) {
    case "create":
      return "Create resource group";
    case "alter":
      return `Edit ${target.group.name}`;
    case "drop":
      return `Drop ${target.group.name}`;
    default:
      return "Assign role";
  }
}

interface FormValues {
  name?: string;
  role?: string;
  group?: string;
  settings?: Record<string, number | null>;
  ioLimits?: Partial<ResourceGroupIOLimit>[];
}

/** One row per tablespace. An empty field is no limit. */
function IOLimitFields({ tablespaces }: { tablespaces: string[] }) {
  const limits = Form.useWatch<Partial<ResourceGroupIOLimit>[] | undefined>("ioLimits") ?? [];
  const used = limits.map((limit) => limit?.tablespace);
  return (
    <Form.Item
      label="Disk I/O limits"
      extra="Per host. Leave a field empty for no limit. Tablespaces with their own limits must be on different disks."
    >
      <Form.List name="ioLimits">
        {(rows, { add, remove }) => (
          <Space direction="vertical" style={{ width: "100%" }}>
            {rows.map((row) => (
              <Card
                key={row.key}
                size="small"
                title={(
                  <Form.Item name={[row.name, "tablespace"]} noStyle rules={[{ required: true, message: "Select a tablespace" }]}>
                    <Select
                      aria-label="Tablespace"
                      placeholder="Tablespace"
                      showSearch
                      style={{ width: 260 }}
                      options={[{ value: "*", label: "All tablespaces" }, ...tablespaces.map((name) => ({ value: name, label: name }))]
                        .map((option) => ({ ...option, disabled: used.includes(option.value) || (option.value === "*" && rows.length > 1) }))}
                    />
                  </Form.Item>
                )}
                extra={<Button aria-label="Remove limit" icon={<DeleteOutlined />} onClick={() => remove(row.name)} />}
              >
                <Space wrap>
                  {IO_LIMITS.map((field) => (
                    <Form.Item key={field.name} name={[row.name, field.name]} noStyle>
                      <InputNumber
                        aria-label={`${field.label} ${field.unit}`}
                        addonBefore={field.label}
                        addonAfter={field.unit}
                        placeholder="no limit"
                        precision={0}
                        min={2}
                        style={{ width: 280 }}
                      />
                    </Form.Item>
                  ))}
                </Space>
              </Card>
            ))}
            <Button icon={<PlusOutlined />} disabled={used.includes("*")} onClick={() => add({})}>Add limit</Button>
          </Space>
        )}
      </Form.List>
    </Form.Item>
  );
}

/** Form, then the exact SQL to confirm, then the result of each statement. */
export default function ResourceGroupChangeModal({ target, groups, maxConnections, tablespaces, ioLimitSupported, onClose }: {
  target: ResourceGroupTarget;
  groups: ResourceGroupInfo[];
  maxConnections: number;
  tablespaces: string[];
  ioLimitSupported: boolean;
  onClose: () => void;
}) {
  const { mode } = useTheme();
  const [form] = Form.useForm<FormValues>();
  // The list refreshes in the background; the dialog keeps what the user saw.
  const [shownGroups] = useState(groups);
  const [change, setChange] = useState<ResourceGroupChange | null>(null);
  const [plan, setPlan] = useState<ResourceGroupPlan | null>(null);
  const [result, setResult] = useState<ResourceGroupChangeResult | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const action: ResourceGroupAction = target.action;
  const editsIOLimits = ioLimitSupported
    && (target.action === "create" || (target.action === "alter" && target.group.ioLimits !== null));
  const usesCpuset = target.action === "alter" && isSet(target.group.cpuset);

  const run = async (work: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await work();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setBusy(false);
    }
  };

  const buildChange = (values: FormValues): ResourceGroupChange => {
    if (target.action === "drop") return { group: target.group.name, fingerprint: target.group.fingerprint };
    if (target.action === "assign-role") {
      const current = shownGroups.find((group) => group.roles.some((role) => role.name === values.role));
      return { group: values.group ?? "", role: values.role, currentGroup: current?.name };
    }
    const settings: Record<string, number> = {};
    for (const [name, value] of Object.entries(values.settings ?? {})) {
      if (typeof value === "number") settings[name] = value;
    }
    const ioLimits = (values.ioLimits ?? []).map((limit) => ({
      tablespace: limit.tablespace ?? "",
      readMBps: limit.readMBps ?? null,
      writeMBps: limit.writeMBps ?? null,
      readIOPS: limit.readIOPS ?? null,
      writeIOPS: limit.writeIOPS ?? null,
    }));
    if (target.action === "create") return { group: values.name ?? "", settings, ioLimits: editsIOLimits ? ioLimits : undefined };
    // Unchanged limits are not sent: they can have parts that the form does not
    // accept, such as a tablespace that was dropped.
    const changed = editsIOLimits && JSON.stringify(ioLimits) !== JSON.stringify(target.group.ioLimits);
    return {
      group: target.group.name,
      fingerprint: target.group.fingerprint,
      settings,
      ioLimits: changed ? ioLimits : undefined,
    };
  };

  const preview = async () => {
    const values = await form.validateFields().catch(() => null);
    if (!values) return;
    await run(async () => {
      const next = buildChange(values);
      setPlan(await previewResourceGroupChange(action, next));
      setChange(next);
      setConfirmed(false);
    });
  };

  const apply = () => run(async () => {
    if (!change) return;
    setResult(await applyResourceGroupChange(action, { ...change, confirmedWarnings: plan?.warnings }));
  });

  const needsConfirmation = (plan?.warnings.length ?? 0) > 0;
  // Each step has its own buttons. Without autoFocus the focus leaves the dialog
  // with the button that was clicked, and Escape and Tab stop working.
  const footer = result ? [
    <Button key="close" type="primary" autoFocus onClick={onClose}>Close</Button>,
  ] : plan ? [
    <Button key="back" autoFocus disabled={busy} onClick={() => { setPlan(null); setError(null); }}>Back</Button>,
    <Button
      key="apply"
      type="primary"
      danger={action === "drop"}
      loading={busy}
      disabled={needsConfirmation && !confirmed}
      onClick={() => void apply()}
    >
      Run this SQL
    </Button>,
  ] : [
    <Button key="cancel" onClick={onClose}>Cancel</Button>,
    <Button key="preview" type="primary" loading={busy} onClick={() => void preview()}>Preview SQL</Button>,
  ];

  return (
    <Modal open title={titleOf(target)} width={680} footer={footer} onCancel={onClose} maskClosable={false} closable={!busy} keyboard={!busy}>
      <ErrorAlert error={error} />
      <Form
        form={form}
        layout="vertical"
        hidden={plan !== null}
        disabled={busy}
        initialValues={{ ioLimits: target.action === "alter" ? target.group.ioLimits ?? [] : [] }}
      >
        {target.action === "drop" && <Text>The group is removed from the cluster. It must have no roles and no queries.</Text>}
        {target.action === "assign-role" && (
          <>
            <Form.Item name="role" label="Role" initialValue={target.role} rules={[{ required: true, message: "Select a role" }]}>
              <Select
                showSearch
                options={shownGroups.flatMap((group) => group.roles
                  .filter((role) => !role.superuser)
                  .map((role) => ({ value: role.name, label: `${role.name} (now in ${group.name})` })))}
              />
            </Form.Item>
            <Form.Item
              name="group"
              label="New resource group"
              initialValue={target.role ? undefined : target.group.name}
              extra="Applies to the next transaction of the role. Superusers cannot be moved here."
              rules={[{ required: true, message: "Select a group" }]}
            >
              <Select
                showSearch
                options={shownGroups
                  .filter((group) => !["admin_group", "system_group"].includes(group.name))
                  .map((group) => ({ value: group.name, label: group.name }))}
              />
            </Form.Item>
          </>
        )}
        {target.action === "create" && (
          <Form.Item name="name" label="Name" rules={[{ required: true, message: "Enter a name" }]}>
            <Input maxLength={63} />
          </Form.Item>
        )}
        {(target.action === "create" || target.action === "alter") && GROUP_SETTINGS.map((setting) => {
          const locked = usesCpuset && setting.name === "cpu_max_percent";
          return (
            <Form.Item
              key={setting.name}
              name={["settings", setting.name]}
              label={setting.label}
              extra={locked ? `The group uses cpuset ${target.action === "alter" ? target.group.cpuset : ""}; a CPU limit would remove it.` : setting.hint}
              initialValue={target.action === "alter" ? groupSettings(target.group)[setting.name] : setting.initial}
              rules={[{ required: true, message: "Enter a number" }]}
            >
              <InputNumber
                disabled={locked}
                precision={0}
                min={setting.min}
                max={setting.name === "concurrency" ? maxConnections : "max" in setting ? setting.max : undefined}
                style={{ width: 200 }}
              />
            </Form.Item>
          );
        })}
        {(target.action === "create" || target.action === "alter") && (editsIOLimits
          ? <IOLimitFields tablespaces={tablespaces} />
          : (
            <Form.Item label="Disk I/O limits">
              <Text type="secondary">
                {ioLimitSupported
                  ? "The current io_limit is not understood here. Change it with SQL."
                  : "Not available: io_limit needs gp_resource_manager = group-v2 and a database version that has it."}
              </Text>
            </Form.Item>
          ))}
      </Form>

      {plan && !result && (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
          {plan.changes.length > 0 && (
            <Table
              size="small"
              rowKey="name"
              pagination={false}
              dataSource={plan.changes}
              columns={[
                { title: "Setting", dataIndex: "name" },
                ...(action === "create" ? [] : [{ title: "Now", dataIndex: "from" }]),
                { title: action === "create" ? "Value" : "New", dataIndex: "to", render: (value: string) => <Text strong>{value}</Text> },
              ]}
            />
          )}
          <Text strong>SQL to run</Text>
          <pre style={getCodeBlockStyle(mode)}>{plan.statements.map((sql) => `${sql};`).join("\n")}</pre>
          {plan.statements.length > 1 && (
            <Text type="secondary">
              The database cannot run these statements in one transaction. If one fails, the later ones are not run and
              the earlier ones stay in effect.
            </Text>
          )}
          {needsConfirmation && (
            <Alert
              type="warning"
              showIcon
              message={plan.warnings.map((warning) => <div key={warning}>{warning}</div>)}
              description={(
                <Checkbox checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)}>
                  I understand, apply it anyway
                </Checkbox>
              )}
            />
          )}
        </Space>
      )}

      {result && (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
          <Alert showIcon type={describeOutcome(result).type} message={describeOutcome(result).text} />
          <Table
            size="small"
            rowKey="sql"
            pagination={false}
            dataSource={result.results}
            columns={[
              {
                title: "Statement",
                dataIndex: "sql",
                render: (sql: string, item) => (
                  <>
                    <span className="mono">{sql}</span>
                    {item.error && <div><Text type="danger">{item.error}</Text></div>}
                    {item.warnings?.map((warning) => <div key={warning}><Text type="warning">{warning}</Text></div>)}
                  </>
                ),
              },
              {
                title: "Result",
                dataIndex: "status",
                width: 110,
                render: (status: keyof typeof STATUS_TAGS) => <Tag color={STATUS_TAGS[status].color}>{STATUS_TAGS[status].text}</Tag>,
              },
            ]}
          />
          {result.readError && <Alert type="warning" showIcon message="The settings could not be read again" description={result.readError} />}
          {result.group && action !== "assign-role" && (
            <Text type="secondary">
              Now in the database: {Object.entries(groupSettings(result.group)).map(([name, value]) => `${name} ${value}`).join(", ")},
              io_limit {isSet(result.group.ioLimit) ? result.group.ioLimits?.map(ioLimitText).join("; ") ?? result.group.ioLimit : "not set"}
            </Text>
          )}
        </Space>
      )}
    </Modal>
  );
}
