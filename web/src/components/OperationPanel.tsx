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
import { Alert, Button, Descriptions, Modal, Progress, Space, Steps, Table, Tag, Tooltip, Typography, message } from "antd";
import dayjs from "dayjs";
import {
  cancelOperation,
  getOperation,
  getOperationLog,
  type Operation,
  type OperationItem,
  type OperationState,
} from "../api/client";
import { isAbortError } from "../api/http";
import { formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import ErrorAlert from "./ErrorAlert";

const { Text, Paragraph } = Typography;

const STATES: Record<OperationState, { label: string; color: string }> = {
  pending: { label: "Not started", color: "default" },
  running: { label: "Running", color: "processing" },
  succeeded: { label: "Succeeded", color: "success" },
  failed: { label: "Failed", color: "error" },
  canceled: { label: "Canceled", color: "warning" },
  interrupted: { label: "Result unknown", color: "warning" },
};

export function OperationStateTag({ state }: { state: OperationState }) {
  const { label, color } = STATES[state];
  return <Tag color={color}>{label}</Tag>;
}

export function operationSeconds(op: Pick<Operation, "started" | "finished">, now = Date.now()): number {
  return Math.max(0, Math.round(((op.finished ? Date.parse(op.finished) : now) - Date.parse(op.started)) / 1000));
}

/** Adds a part to the text that is shown. The text stays short enough for the browser. */
export function appendLog(text: string, part: string, limit = 1 << 20): string {
  const joined = text + part;
  if (joined.length <= limit) return joined;
  const cut = joined.length - limit;
  return joined.slice(joined.indexOf("\n", cut) + 1);
}

function OperationLog({ id, running }: { id: string; running: boolean }) {
  const [text, setText] = useState("");
  const [error, setError] = useState<Error | null>(null);
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const next = useRef(-1);

  useEffect(() => {
    setText("");
    next.current = -1;
  }, [id]);

  // When it ends, this runs once more and reads the rest.
  useEffect(() => {
    const controller = new AbortController();
    let timer: number | undefined;
    const read = async () => {
      let more = false;
      try {
        const part = await getOperationLog(id, next.current, { signal: controller.signal });
        next.current = part.next;
        if (part.text) setText((current) => appendLog(current, part.text));
        more = part.text !== "" && part.next < part.size;
        setError(null);
      } catch (err) {
        if (isAbortError(err)) return;
        setError(err instanceof Error ? err : new Error(String(err)));
      }
      if (!controller.signal.aborted && (more || running)) timer = window.setTimeout(() => void read(), more ? 0 : 2000);
    };
    void read();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [id, running]);

  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [text]);

  return (
    <>
      <ErrorAlert error={error} />
      <pre
        ref={box}
        className="mono"
        tabIndex={0}
        aria-label="Output of the utility"
        onScroll={(event) => {
          const { scrollHeight, scrollTop, clientHeight } = event.currentTarget;
          follow.current = scrollHeight - scrollTop - clientHeight < 40;
        }}
        style={{
          margin: 0, padding: 12, maxHeight: 360, overflow: "auto", whiteSpace: "pre-wrap", overflowWrap: "anywhere",
          background: "var(--cc-bg-code)", border: "1px solid var(--cc-border)", borderRadius: 6, fontSize: 12,
        }}
      >
        {text || (running ? "Waiting for output…" : "There is no output.")}
      </pre>
    </>
  );
}

const itemColumns = [
  { title: "Part", dataIndex: "name", width: 260 },
  { title: "State", dataIndex: "state", width: 170 },
  {
    title: "Progress",
    dataIndex: "percent",
    width: 200,
    render: (percent: number | null) => (percent === null ? "—" : <Progress percent={Math.floor(percent)} size="small" />),
  },
  { title: "Detail", dataIndex: "detail", render: (detail: string) => detail || "—" },
];

const RESULTS: Partial<Record<OperationState, { type: "success" | "error" | "warning"; title: string }>> = {
  succeeded: { type: "success", title: "Done, and the cluster was checked" },
  failed: { type: "error", title: "It failed" },
  canceled: { type: "warning", title: "It was canceled" },
  interrupted: { type: "warning", title: "Nobody knows how it ended. Check the cluster." },
};

function Result({ operation }: { operation: Operation }) {
  const result = RESULTS[operation.state];
  if (!result) return null;
  const nextSteps = operation.nextSteps ?? [];
  return (
    <Alert
      type={result.type}
      showIcon
      message={result.title}
      description={(operation.message || nextSteps.length > 0) && (
        <>
          {operation.message && <Paragraph style={{ marginBottom: 4 }}>{operation.message}</Paragraph>}
          {nextSteps.length > 0 && (
            <>
              <Text strong>What to do next</Text>
              <ul style={{ margin: 0, paddingInlineStart: 20 }}>
                {nextSteps.map((step) => <li key={step}>{step}</li>)}
              </ul>
            </>
          )}
        </>
      )}
    />
  );
}

/** Follows one operation: steps, progress, output, result and what to do next. */
export default function OperationPanel({ id, onFinished }: {
  id: string;
  /** Called when the operation ends while the panel is open. */
  onFinished?: (operation: Operation) => void;
}) {
  const { data, error, refresh } = useApi(
    (signal) => getOperation(id, { signal }),
    [id],
    (current) => (!current || current.state === "running" ? 2000 : 0),
  );
  const operation = data?.id === id ? data : null;
  const running = operation?.state === "running";
  const canSeeLog = useCan("operate");
  const canCancel = useCan("admin");
  const [, setTick] = useState(0);
  const wasRunning = useRef("");
  const finished = useRef(onFinished);
  finished.current = onFinished;

  useEffect(() => {
    if (!operation) return;
    if (running) wasRunning.current = id;
    else if (wasRunning.current === id) {
      wasRunning.current = "";
      finished.current?.(operation);
    }
  }, [operation, running, id]);

  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => setTick((tick) => tick + 1), 1000);
    return () => window.clearInterval(timer);
  }, [running]);

  if (!operation) return error ? <ErrorAlert error={error} /> : <Text type="secondary">Loading…</Text>;

  const steps = operation.steps ?? [];
  const items = operation.items ?? [];
  const step = steps.find((candidate) => candidate.state === "running");
  const whyNot = operation.canceledBy
    ? `${operation.canceledBy} asked it to stop.`
    : step ? step.noCancel : "No utility runs at the moment.";
  const cancel = () =>
    Modal.confirm({
      title: `Stop "${operation.title}"?`,
      content: "The utility is asked to stop. What it already did stays, so the cluster may need another run.",
      okText: "Stop it",
      okButtonProps: { danger: true },
      cancelText: "Keep running",
      onOk: async () => {
        try {
          await cancelOperation(id);
        } catch (err) {
          message.error(err instanceof Error ? err.message : String(err));
        }
        refresh();
      },
    });

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      <Space wrap>
        <Text strong>{operation.title}</Text>
        <OperationStateTag state={operation.state} />
        {operation.checking && <Text type="secondary">Checking the cluster…</Text>}
        {running && canCancel && (
          <Tooltip title={whyNot}>
            <Button size="small" danger disabled={whyNot !== ""} onClick={cancel}>Stop</Button>
          </Tooltip>
        )}
      </Space>
      <Result operation={operation} />
      <Descriptions
        size="small"
        column={{ xs: 1, md: 2, xl: 4 }}
        items={[
          { key: "target", label: "Target", children: operation.target || "—" },
          { key: "user", label: "Started by", children: operation.user || "Command Center" },
          { key: "started", label: "Started", children: dayjs(operation.started).format("YYYY-MM-DD HH:mm:ss") },
          { key: "time", label: running ? "Running for" : "Took", children: formatDuration(operationSeconds(operation)) },
          ...(operation.reason ? [{ key: "reason", label: "Reason", children: operation.reason }] : []),
        ]}
      />
      {running && <Text type="secondary">You can close this page. The operation goes on, and it is here when you come back.</Text>}
      <Steps
        direction="vertical"
        size="small"
        items={steps.map((item) => ({
          title: (
            <Space wrap size={8}>
              {item.title}
              <OperationStateTag state={item.state} />
              {item.exitCode !== null && item.exitCode !== 0 && <Text type="secondary">exit code {item.exitCode}</Text>}
            </Space>
          ),
          description: item.command && <span className="mono" style={{ overflowWrap: "anywhere" }}>{item.command}</span>,
          status: item.state === "succeeded" ? "finish" as const
            : item.state === "running" ? "process" as const
              : item.state === "pending" ? "wait" as const : "error" as const,
        }))}
      />
      {items.length > 0 && (
        <Table<OperationItem>
          size="small"
          rowKey="name"
          columns={itemColumns}
          dataSource={items}
          pagination={items.length > 20 ? { pageSize: 20 } : false}
          scroll={{ x: 800 }}
        />
      )}
      {canSeeLog
        ? <OperationLog id={id} running={running} />
        : <Text type="secondary">Operators and admins can see the commands and the output.</Text>}
    </Space>
  );
}
