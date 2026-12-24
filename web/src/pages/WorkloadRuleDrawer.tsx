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

import { useCallback, useRef, useState } from "react";
import {
  Alert,
  Button,
  Checkbox,
  Divider,
  Drawer,
  Form,
  Input,
  InputNumber,
  Modal,
  Radio,
  Select,
  Space,
  Switch,
  Tooltip,
  Typography,
  message,
  type InputRef,
} from "antd";
import { DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import { saveWorkloadRule, type WorkloadRuleInput } from "../api/client";
import { ApiError } from "../api/http";
import UnitInput from "../components/UnitInput";
import {
  ACTIONS,
  CONDITIONS,
  IDLE,
  actionText,
  acts,
  allowedActions,
  allowedConditions,
  filterTexts,
  toInput,
} from "./workloadRules";
import WorkloadRuleTest from "./WorkloadRuleTest";

const { Text } = Typography;

/** Explains what an acting rule will do, before it may do it. */
export function confirmActing(rule: WorkloadRuleInput, onOk: () => Promise<void>) {
  Modal.confirm({
    title: `Let "${rule.name}" act?`,
    content: (
      <>
        <p>From the next check on, the rule does this without asking: <Text strong>{actionText(rule)}</Text>.</p>
        <p>It applies to: {filterTexts(rule).join(", ")}.</p>
      </>
    ),
    okText: "Let it act",
    okType: "danger",
    onOk,
  });
}

function ThresholdInput({ type, value, onChange, id }: {
  type: string;
  id?: string;
  value?: number | null;
  onChange?: (value: number | null) => void;
}) {
  const unit = CONDITIONS[type]?.unit ?? "count";
  const label = `${CONDITIONS[type]?.label ?? type} at least`;
  if (unit === "seconds" || unit === "bytes") {
    return <UnitInput key={type} id={id} aria-label={label} unit={unit} min={0} value={value} onChange={onChange} />;
  }
  return (
    <InputNumber
      id={id}
      aria-label={label}
      min={0}
      max={unit === "percent" ? 100 : undefined}
      addonAfter={unit === "percent" ? "%" : undefined}
      style={{ width: "100%" }}
      value={value}
      onChange={onChange}
    />
  );
}

interface Props {
  rule: WorkloadRuleInput;
  /** The version of the rules that the user has seen. */
  version: number;
  /** The newest version that the page has loaded. */
  latestVersion: number;
  onClose: () => void;
  refresh: () => void;
}

export default function WorkloadRuleDrawer({ rule, version: seenVersion, latestVersion, onClose, refresh }: Props) {
  const [form] = Form.useForm<WorkloadRuleInput>();
  const nameRef = useRef<InputRef>(null);
  const [version, setVersion] = useState(seenVersion);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const isNew = !rule.id;
  const values = Form.useWatch([], form) as WorkloadRuleInput | undefined;
  const conditions = Form.useWatch("conditions", form) ?? rule.conditions;
  const action = Form.useWatch("action", form) ?? rule.action;
  const types = conditions.map((condition) => condition?.type ?? "");
  const idle = types.includes(IDLE);

  const current = useCallback(
    () => toInput({ ...rule, ...(form.getFieldsValue(true) as WorkloadRuleInput) }),
    [form, rule],
  );

  const save = async (input: WorkloadRuleInput) => {
    setSaving(true);
    setError(null);
    try {
      await saveWorkloadRule(version, input);
      message.success(isNew ? "Rule created. It records what it would do in the history." : "Rule saved");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setSaving(false);
      refresh();
    }
  };

  const submit = () => {
    const input = current();
    input.forSeconds ??= 0;
    if (!acts(input)) {
      void save(input);
      return;
    }
    if (!input.role && !input.database && !input.resourceGroup && !input.applicationName) {
      setError(new Error("A rule that acts needs a role, a database, a resource group or an application name."));
      return;
    }
    confirmActing(input, () => save(input));
  };

  // The other fields must fit the conditions.
  const setTypes = (next: string[]) => {
    const allowed = allowedActions(next);
    if (!allowed.includes(form.getFieldValue("action") as string)) form.setFieldValue("action", allowed[0]);
    if (next.includes(IDLE)) form.setFieldValue("queryPattern", undefined);
    else form.setFieldValue("excludeIdleInTransaction", false);
  };

  return (
    <Drawer
      open
      width={620}
      title={isNew ? "New workload rule" : "Edit workload rule"}
      onClose={onClose}
      maskClosable={false}
      afterOpenChange={(open) => { if (open) nameRef.current?.focus(); }}
      footer={
        <>
          {error && (
            <Alert
              type="error"
              showIcon
              style={{ marginBottom: 12 }}
              message="Not saved"
              description={error.message}
              action={
                error instanceof ApiError && error.status === 409 && latestVersion !== version ? (
                  <Button size="small" onClick={() => { setVersion(latestVersion); setError(null); }}>Keep my input</Button>
                ) : undefined
              }
            />
          )}
          <Space>
            <Button type="primary" loading={saving} onClick={() => form.submit()}>Save</Button>
            <Button onClick={onClose}>Cancel</Button>
          </Space>
        </>
      }
    >
      <Form form={form} layout="vertical" initialValues={rule} onFinish={submit}>
        <Form.Item name="name" label="Name" rules={[{ required: true, whitespace: true, message: "Enter a name" }]}>
          <Input maxLength={100} ref={nameRef} />
        </Form.Item>

        <Divider orientation="left" plain>When all of this holds</Divider>
        <Form.List name="conditions">
          {(fields, { add, remove }) => (
            <>
              {fields.map((field, index) => {
                const type = types[index] ?? "";
                return (
                  <div key={field.key} style={{ display: "flex", gap: 8, alignItems: "flex-start" }}>
                    <Form.Item name={[field.name, "type"]} style={{ flex: "0 0 200px" }}>
                      <Select
                        aria-label="Condition"
                        options={allowedConditions(types, index).map((value) => ({ value, label: CONDITIONS[value]?.label }))}
                        onChange={(value: string) => {
                          // The old number means nothing in the new unit.
                          form.setFieldValue(["conditions", field.name, "threshold"], CONDITIONS[value]?.initial);
                          setTypes(types.map((item, i) => (i === index ? value : item)));
                        }}
                      />
                    </Form.Item>
                    <Form.Item
                      name={[field.name, "threshold"]}
                      style={{ flex: 1 }}
                      extra={CONDITIONS[type]?.help}
                      rules={[{ type: "number", required: true, min: Number.MIN_VALUE, message: "Enter a number above 0" }]}
                    >
                      <ThresholdInput type={type} />
                    </Form.Item>
                    <Tooltip title="Remove condition">
                      <Button
                        icon={<DeleteOutlined />}
                        aria-label={`Remove ${CONDITIONS[type]?.label ?? "condition"}`}
                        disabled={fields.length === 1}
                        onClick={() => {
                          remove(field.name);
                          setTypes(types.filter((_, i) => i !== index));
                        }}
                      />
                    </Tooltip>
                  </div>
                );
              })}
              {!idle && (
                <Button
                  type="dashed"
                  icon={<PlusOutlined />}
                  style={{ marginBottom: 24 }}
                  disabled={allowedConditions([...types, ""], types.length).length === 0}
                  onClick={() => {
                    const next = allowedConditions([...types, ""], types.length)[0] ?? "";
                    add({ type: next, threshold: CONDITIONS[next]?.initial });
                    setTypes([...types, next]);
                  }}
                >
                  Add condition
                </Button>
              )}
            </>
          )}
        </Form.List>
        <Form.Item name="forSeconds" label="And has held for" extra="0 means that one check is enough.">
          <UnitInput unit="seconds" min={0} />
        </Form.Item>

        <Divider orientation="left" plain>For these sessions</Divider>
        <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", columnGap: 16 }}>
          <Form.Item name="role" label="Role"><Input placeholder="Any" maxLength={200} /></Form.Item>
          <Form.Item name="database" label="Database"><Input placeholder="Any" maxLength={200} /></Form.Item>
          <Form.Item name="resourceGroup" label="Resource group"><Input placeholder="Any" maxLength={200} /></Form.Item>
          <Form.Item name="applicationName" label="Application name"><Input placeholder="Any" maxLength={200} /></Form.Item>
        </div>
        {idle ? (
          <Form.Item name="excludeIdleInTransaction" valuePropName="checked">
            <Checkbox>Leave out sessions that are idle in a transaction</Checkbox>
          </Form.Item>
        ) : (
          <Form.Item
            name="queryPattern"
            label="SQL text matches"
            extra="Regular expression (RE2). Upper and lower case are the same. Only the first 8 kB of the text are searched."
          >
            <Input className="mono" placeholder="Any" maxLength={500} />
          </Form.Item>
        )}
        <Form.Item
          name="includeSuperusers"
          valuePropName="checked"
          extra="Sessions of Command Center itself are always left alone, and sessions of gpadmin are never ended."
        >
          <Checkbox>Include superusers</Checkbox>
        </Form.Item>

        <Divider orientation="left" plain>Do this</Divider>
        <Form.Item name="action" label="Action">
          <Select options={allowedActions(types).map((value) => ({ value, label: ACTIONS[value] }))} />
        </Form.Item>
        {action === "move_resource_group" && (
          <Form.Item
            name="targetResourceGroup"
            label="Target resource group"
            extra="Works only on clusters that use resource groups."
            rules={[{ required: true, whitespace: true, message: "Enter a resource group" }]}
          >
            <Input maxLength={200} />
          </Form.Item>
        )}
        {action !== "log" && (
          <Form.Item
            name="enforce"
            label="Mode"
            extra={isNew ? "A new rule starts as a dry run. See in the history what it would do, then edit it to let it act." : undefined}
          >
            <Radio.Group>
              <Radio value={false}>Dry run: only record what it would do</Radio>
              <Radio value={true} disabled={isNew}>Act</Radio>
            </Radio.Group>
          </Form.Item>
        )}
        <Form.Item name="enabled" label="Enabled" valuePropName="checked">
          <Switch />
        </Form.Item>

        <Divider orientation="left" plain>Test</Divider>
        {/* A changed rule needs a new test. */}
        <WorkloadRuleTest key={JSON.stringify(values)} ruleOf={current} />
      </Form>
    </Drawer>
  );
}
