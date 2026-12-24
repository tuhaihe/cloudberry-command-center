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

import { useEffect, useRef, useState } from "react";
import { Alert, Button, Checkbox, Form, Input, Space } from "antd";
import { matchHba, type HbaConnection, type HbaMatch } from "../api/client";

/** Says in one sentence what the server does with a connection. */
export function describeMatch(match: HbaMatch): { type: "success" | "error" | "info"; title: string; detail: string } {
  const rule = match.rule;
  const unknown = match.knownUser ? "" : " This user does not exist in the database.";
  if (!rule) {
    return { type: "error", title: "Refused: no rule matches", detail: `The server refuses a connection without a rule.${unknown}` };
  }
  const line = [rule.type, rule.databases.join(","), rule.users.join(","), rule.address, rule.method, ...(rule.options ?? [])]
    .filter(Boolean)
    .join(" ");
  if (rule.method === "reject") return { type: "error", title: `Refused by line ${rule.line}`, detail: `${line}.${unknown}` };
  if (rule.method === "trust") {
    return { type: "success", title: `Allowed without a password by line ${rule.line}`, detail: `${line}.${unknown}` };
  }
  return { type: "info", title: `Line ${rule.line} asks for ${rule.method}`, detail: `${line}.${unknown}` };
}

export default function HbaMatchForm({ file, content, onMatch }: {
  /** The hash of the current file. */
  file?: string;
  /** A text that is not saved yet; without it the current file is used. */
  content?: string;
  onMatch?: (line: number | null) => void;
}) {
  const [checking, setChecking] = useState(false);
  const [match, setMatch] = useState<HbaMatch | null>(null);
  const [error, setError] = useState<string | null>(null);

  const requestRef = useRef(0);

  // An answer for other values or another text says nothing about these.
  const forget = () => {
    requestRef.current++;
    setChecking(false);
    setMatch(null);
    setError(null);
    onMatch?.(null);
  };

  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(forget, [file, content]);

  const check = async (values: HbaConnection) => {
    forget();
    const request = requestRef.current;
    setChecking(true);
    try {
      const result = await matchHba({ ...values, address: values.address ?? "", ssl: Boolean(values.ssl) }, content);
      if (request !== requestRef.current) return;
      setMatch(result);
      onMatch?.(result.rule?.line ?? null);
    } catch (err) {
      if (request === requestRef.current) setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (request === requestRef.current) setChecking(false);
    }
  };

  const result = match && describeMatch(match);
  return (
    <>
      <Form<HbaConnection> layout="inline" onFinish={(values) => void check(values)} onValuesChange={forget} style={{ rowGap: 12 }}>
        <Form.Item name="user" label="User" rules={[{ required: true, message: "Enter a user" }]}>
          <Input style={{ width: 150 }} autoComplete="off" />
        </Form.Item>
        <Form.Item name="database" label="Database" rules={[{ required: true, message: "Enter a database" }]}>
          <Input style={{ width: 150 }} autoComplete="off" />
        </Form.Item>
        <Form.Item name="address" label="Client IP address">
          <Input style={{ width: 210 }} placeholder="Empty: Unix socket" autoComplete="off" />
        </Form.Item>
        <Form.Item name="ssl" valuePropName="checked">
          <Checkbox>SSL</Checkbox>
        </Form.Item>
        <Button htmlType="submit" loading={checking}>Find the rule</Button>
      </Form>
      <div aria-live="polite">
        {error && <Alert type="error" showIcon style={{ marginTop: 12 }} message="Not checked" description={error} />}
        {result && (
          <Alert
            type={result.type}
            showIcon
            style={{ marginTop: 12 }}
            message={result.title}
            description={<Space className="mono" wrap>{result.detail}</Space>}
          />
        )}
      </div>
    </>
  );
}
