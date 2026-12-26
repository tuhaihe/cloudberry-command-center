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
import { Alert, Input, Modal, Space, Spin, Typography } from "antd";
import type { Operation, OperationPreview, OperationsStatus, OperationStart } from "../api/client";
import { ApiError } from "../api/http";

const { Text, Paragraph } = Typography;

/** Says why operations cannot start here, and how to change that. */
export function OperationsNotice({ status }: { status: OperationsStatus | null }) {
  if (!status || (status.enabled && status.available)) return null;
  if (!status.enabled) {
    return (
      <Alert
        type="info"
        showIcon
        message="Cluster operations are off"
        description={<>
          You can see what an operation would do, but not start it. To turn them on, set <code>cluster_operations.enabled: true</code> and
          a <code>state_dir</code> in the config file of the coordinator, and restart Command Center.
        </>}
      />
    );
  }
  return <Alert type="warning" showIcon message="Cluster operations cannot run here" description={status.reason} />;
}

function List({ type, title, lines }: { type: "error" | "warning"; title: string; lines: string[] | null }) {
  if (!lines?.length) return null;
  return (
    <Alert
      type={type}
      showIcon
      message={title}
      description={<ul style={{ margin: 0, paddingInlineStart: 20 }}>{lines.map((line) => <li key={line}>{line}</li>)}</ul>}
    />
  );
}

/** True when the answer to a start got lost: the operation may run. */
export function startIsUnknown(err: unknown): boolean {
  return !(err instanceof ApiError) || err.status === 502 || err.status === 504;
}

/** Says why the start button is off, or "" when it is on. */
export function startBlocker(preview: OperationPreview | null, status: OperationsStatus | null, typed: string): string {
  if (!status) return "Command Center has not answered yet.";
  if (!status.enabled) return "Cluster operations are off.";
  if (!status.available) return status.reason;
  if (!preview) return "There is no preview yet.";
  const blocker = preview.blockers?.[0];
  if (blocker) return blocker;
  if (preview.confirm && typed.trim() !== preview.confirm) return `Type ${preview.confirm} to confirm.`;
  return "";
}

/**
 * Shows what an operation will do and starts it. Mount it only while it is open.
 * When the cluster changed since the preview, it shows a new one.
 */
export default function StartOperationModal<P extends OperationPreview>({
  title, okText, danger, status, options, previewKey, loadPreview, details, start, onStarted, onClose,
}: {
  title: string;
  okText: string;
  danger?: boolean;
  status: OperationsStatus | null;
  /** Choices of the user, above the preview. */
  options?: ReactNode;
  /** A new value loads a new preview. */
  previewKey: string;
  loadPreview: (signal: AbortSignal) => Promise<P>;
  /** More about the preview, for example a table. */
  details?: (preview: P) => ReactNode;
  start: (request: OperationStart) => Promise<Operation>;
  onStarted: (operation: Operation) => void;
  onClose: () => void;
}) {
  const [preview, setPreview] = useState<P | null>(null);
  const [error, setError] = useState<{ hint?: boolean; title: string; text: string } | null>(null);
  const [round, setRound] = useState(0);
  const [reason, setReason] = useState("");
  const [typed, setTyped] = useState("");
  const [starting, setStarting] = useState(false);
  const load = useRef(loadPreview);
  load.current = loadPreview;

  useEffect(() => {
    const controller = new AbortController();
    setPreview(null);
    setTyped("");
    load.current(controller.signal).then(
      (loaded) => { if (!controller.signal.aborted) setPreview(loaded); },
      (err: unknown) => {
        if (controller.signal.aborted) return;
        const text = err instanceof Error ? err.message : String(err);
        // 400 says what the form still needs. That is not a failure.
        setError(err instanceof ApiError && err.status === 400
          ? { hint: true, title: "No preview yet", text }
          : { title: "There is no preview", text });
      },
    );
    return () => controller.abort();
  }, [previewKey, round]);

  useEffect(() => setError(null), [previewKey]);

  const run = async () => {
    if (!preview) return;
    setStarting(true);
    setError(null);
    try {
      onStarted(await start({ hash: preview.hash, confirm: typed.trim(), reason: reason.trim() }));
    } catch (err) {
      const text = err instanceof Error ? err.message : String(err);
      setError(startIsUnknown(err)
        ? { title: "Nobody knows if it started", text: `There was no answer (${text}). Close this and look at the history before you try again.` }
        : { title: "Not started", text });
      if (err instanceof ApiError && err.status === 409) setRound((value) => value + 1);
    } finally {
      setStarting(false);
    }
  };

  const blocker = startBlocker(preview, status, typed);
  const files = Object.entries(preview?.files ?? {});
  return (
    <Modal
      open
      title={title}
      width="min(900px, 95vw)"
      maskClosable={false}
      okText={okText}
      okButtonProps={{ danger, disabled: blocker !== "", loading: starting }}
      cancelButtonProps={{ disabled: starting }}
      onOk={() => void run()}
      onCancel={() => { if (!starting) onClose(); }}
    >
      <Space direction="vertical" size={12} style={{ width: "100%" }}>
        <OperationsNotice status={status} />
        {options}
        {error?.hint && <Typography.Text type="secondary" role="status">{error.title}. {error.text}</Typography.Text>}
        {error && !error.hint && <Alert type="error" showIcon message={error.title} description={error.text} />}
        {!preview && !error && <Spin tip="Looking at the cluster…"><div style={{ height: 80 }} /></Spin>}
        {preview && (
          <>
            <List type="error" title="It cannot start" lines={preview.blockers} />
            {!!preview.changes?.length && (
              <div>
                <Text strong>What will happen</Text>
                <ul style={{ margin: 0, paddingInlineStart: 20 }}>{preview.changes.map((line) => <li key={line}>{line}</li>)}</ul>
              </div>
            )}
            {details?.(preview)}
            <List type="warning" title="Before you start" lines={preview.warnings} />
            {!!preview.commands?.length && (
              <div>
                <Text strong>Commands</Text>
                {preview.commands.map((command, index) => (
                  <Paragraph key={index} copyable className="mono" style={{ margin: 0, overflowWrap: "anywhere" }}>{command}</Paragraph>
                ))}
                {files.map(([name, content]) => (
                  <div key={name} style={{ marginTop: 8 }}>
                    <Text type="secondary">{`{dir}/${name}`}, written by Command Center:</Text>
                    <pre className="mono" style={{ margin: 0, maxHeight: 160, overflow: "auto" }}>{content}</pre>
                  </div>
                ))}
              </div>
            )}
            {!preview.blockers?.length && (
              <>
                <Input aria-label="Reason" placeholder="Reason (optional), kept in the audit log" maxLength={200}
                  value={reason} onChange={(event) => setReason(event.target.value)} />
                {preview.confirm && (
                  <label>
                    Type <Text code>{preview.confirm}</Text> to confirm
                    <Input value={typed} autoComplete="off" onChange={(event) => setTyped(event.target.value)} />
                  </label>
                )}
              </>
            )}
          </>
        )}
      </Space>
    </Modal>
  );
}
