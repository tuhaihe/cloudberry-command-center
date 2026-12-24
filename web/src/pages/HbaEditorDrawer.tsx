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
import { Alert, Button, Collapse, Drawer, Modal, Space, Typography, message } from "antd";
import Editor from "react-simple-code-editor";
import { ApiError } from "../api/http";
import { previewHba, saveHba, type HbaCheck, type HbaFile } from "../api/client";
import DiffView from "../components/DiffView";
import HbaMatchForm from "./HbaMatchForm";

const { Text } = Typography;

function highlight(code: string) {
  return code.split("\n").map((line, index) => (
    <span key={index} className={line.trimStart().startsWith("#") ? "hba-comment" : undefined}>
      {index > 0 && "\n"}
      {line}
    </span>
  ));
}

/** Puts the cursor on the first rule, below the long header of the file. */
function focusFirstRule() {
  const box = document.getElementById("hba-text") as HTMLTextAreaElement | null;
  if (!box) return;
  const lines = box.value.split("\n");
  const first = Math.max(0, lines.findIndex((line) => line.trim() !== "" && !line.trimStart().startsWith("#")));
  const start = lines.slice(0, first).reduce((length, line) => length + line.length + 1, 0);
  box.focus();
  box.setSelectionRange(start, start);
  const editor = box.closest(".hba-editor");
  if (editor) editor.scrollTop = (box.offsetHeight / lines.length) * Math.max(0, first - 2);
}

export default function HbaEditorDrawer({ file, initial, title, onClose, onSaved, onStale }: {
  file: HbaFile;
  /** The text to start with: the file itself or an old version. */
  initial: string;
  title: string;
  onClose: () => void;
  onSaved: () => void;
  /** Reads the file again after somebody else changed it. */
  onStale: () => void;
}) {
  const [text, setText] = useState(initial);
  const [reviewed, setReviewed] = useState<{ text: string; check: HbaCheck } | null>(null);
  // A review that comes back after another edit is not about this text.
  const check = reviewed?.text === text ? reviewed.check : null;
  const [busy, setBusy] = useState<"check" | "save" | null>(null);
  const [error, setError] = useState<{ title: string; text: string; stale: boolean } | null>(null);
  const reviewRef = useRef<HTMLDivElement>(null);
  const changed = text !== file.content;

  useEffect(() => {
    if (check || error) reviewRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [check, error]);

  const fail = (title: string, err: unknown) => {
    const text = err instanceof Error ? err.message : String(err);
    setError({ title, text, stale: err instanceof ApiError && err.status === 409 });
  };

  const review = async () => {
    setBusy("check");
    setError(null);
    setReviewed(null);
    try {
      setReviewed({ text, check: await previewHba(file.hash, text) });
    } catch (err) {
      fail("Not checked", err);
    } finally {
      setBusy(null);
    }
  };

  const save = async () => {
    setBusy("save");
    setError(null);
    try {
      await saveHba(file.hash, text);
      message.success("Saved. The server uses the new rules.");
      onSaved();
    } catch (err) {
      fail("Not saved", err);
    } finally {
      setBusy(null);
    }
  };

  const discard = (then: () => void) => {
    if (!changed) return then();
    Modal.confirm({ title: "Discard your changes?", okText: "Discard", okButtonProps: { danger: true }, cancelText: "Keep editing", onOk: then });
  };

  const refused = check !== null && (check.errors.length > 0 || check.blocked.length > 0);
  return (
    <Drawer
      open
      width="min(1100px, 95vw)"
      title={title}
      maskClosable={false}
      onClose={() => { if (busy !== "save") discard(onClose); }}
      afterOpenChange={(open) => { if (open) focusFirstRule(); }}
      footer={
        <Space wrap>
          {check && !refused && check.diff ? (
            <Button type="primary" loading={busy === "save"} onClick={() => void save()}>Save and reload the server</Button>
          ) : (
            <Button type="primary" loading={busy === "check"} disabled={!changed} onClick={() => void review()}>Review changes</Button>
          )}
          <Button disabled={busy === "save"} onClick={() => discard(onClose)}>Cancel</Button>
          {!changed && <Text type="secondary">Nothing is changed yet.</Text>}
        </Space>
      }
    >
      <label htmlFor="hba-text"><Text strong>Text of pg_hba.conf</Text></label>
      <br />
      <Text type="secondary">
        The first matching rule decides. Open sessions stay connected; the rules apply to new connections.
      </Text>
      <div className="hba-editor">
        <pre className="mono hba-lines" aria-hidden="true">{text.split("\n").map((_, index) => index + 1).join("\n")}</pre>
        <Editor
          value={text}
          onValueChange={(value) => { setText(value); setError(null); }}
          highlight={highlight}
          padding={0}
          textareaId="hba-text"
          disabled={busy === "save"}
          ignoreTabKey
          className="mono"
        />
      </div>

      <div ref={reviewRef} aria-live="polite">
        {error && (
          <Alert
            type="error"
            showIcon
            style={{ marginTop: 16 }}
            message={error.title}
            description={error.text}
            action={error.stale && <Button size="small" onClick={() => discard(onStale)}>Load the current file</Button>}
          />
        )}
        {check && (
          <Space direction="vertical" size={12} style={{ width: "100%", marginTop: 16 }}>
            {check.errors.length > 0 && (
              <Alert type="error" showIcon message="These lines are not valid"
                description={check.errors.map((item) => <div key={item.line}>Line {item.line}: {item.text}</div>)} />
            )}
            {check.blocked.length > 0 && (
              <Alert type="error" showIcon message="This file cannot be saved"
                description={check.blocked.map((item) => <div key={item}>{item}</div>)} />
            )}
            {check.warnings.length > 0 && (
              <Alert type="warning" showIcon message="Rules that let many in without a password"
                description={check.warnings.map((item) => <div key={item.line}>Line {item.line}: {item.text}</div>)} />
            )}
            {check.diff ? <><Text strong>Your changes</Text><DiffView diff={check.diff} /></> : <Text>The text is the same as the file.</Text>}
          </Space>
        )}
      </div>

      <Collapse
        style={{ marginTop: 16 }}
        items={[{ key: "match", label: "Test a connection with this text", children: <HbaMatchForm content={text} /> }]}
      />
    </Drawer>
  );
}
