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
import { Alert, Button, Drawer, Form, InputNumber, Space, message } from "antd";
import {
  setRecommendationLimits,
  type RecommendationLimits,
  type RecommendationLimitsState,
  type RecommendationThresholds,
} from "../api/client";

const FIELDS: Array<{ name: keyof RecommendationLimits; label: string; unit: string; whole?: boolean }> = [
  { name: "vacuumMinDeadTuples", label: "VACUUM: dead rows, at least", unit: "rows", whole: true },
  { name: "vacuumDeadTuplePercent", label: "VACUUM: share of dead rows, at least", unit: "%" },
  { name: "vacuumBloatPercent", label: "VACUUM: bloat, at least", unit: "%" },
  { name: "vacuumAoInvisiblePercent", label: "VACUUM: hidden rows of append-optimized tables, at least", unit: "%" },
  { name: "analyzeMinModifiedRows", label: "ANALYZE: changed rows, at least", unit: "rows", whole: true },
  { name: "analyzeModifiedPercent", label: "ANALYZE: share of changed rows, at least", unit: "%" },
  { name: "indexBloatPercent", label: "Index bloat, at least", unit: "%" },
  { name: "freezeMinAge", label: "Transaction age, at least", unit: "transactions", whole: true },
  { name: "skewMinCoefficient", label: "Data skew: coefficient, at least", unit: "" },
];

export default function RecommendationLimitsDrawer({ thresholds, state, onClose, onSaved }: {
  thresholds: RecommendationThresholds;
  state: RecommendationLimitsState;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const save = async (limits: RecommendationLimits | null) => {
    setSaving(true);
    setError(null);
    try {
      await setRecommendationLimits(state.version, limits);
      message.success("Limits saved. The next scan uses them.");
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Drawer open width={440} title="Recommendation limits" onClose={onClose} maskClosable={false}>
      <Form<RecommendationLimits>
        layout="vertical"
        // Only the fields of this form: the server refuses unknown ones.
        initialValues={Object.fromEntries(FIELDS.map((field) => [field.name, thresholds[field.name]]))}
        onFinish={(values) => void save(values)}
      >
        {error && <Alert type="error" showIcon style={{ marginBottom: 16 }} message="Not saved" description={error} />}
        {FIELDS.map((field) => (
          <Form.Item key={field.name} name={field.name} label={field.label} rules={[{ required: true, message: "Enter a number" }]}>
            <InputNumber
              min={0}
              max={field.whole ? 1e12 : 1000}
              precision={field.whole ? 0 : undefined}
              addonAfter={field.unit || undefined}
              style={{ width: "100%" }}
            />
          </Form.Item>
        ))}
        <Alert type="info" style={{ marginBottom: 16 }} message="0 turns a limit off. The next scan uses the new limits, for all users and also for the VACUUM backlog in Maintenance." />
        <Space wrap>
          <Button type="primary" htmlType="submit" loading={saving}>Save</Button>
          {state.changed && <Button disabled={saving} onClick={() => void save(null)}>Use the config file</Button>}
          <Button onClick={onClose}>Cancel</Button>
        </Space>
      </Form>
    </Drawer>
  );
}
