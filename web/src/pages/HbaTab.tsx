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
import { useSearchParams } from "react-router-dom";
import { Alert, Button, Card, Collapse, Drawer, Input, Segmented, Space, Table, Tag, Typography, message } from "antd";
import { EditOutlined, HistoryOutlined, ReloadOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import {
  getHba,
  getHbaStandby,
  getHbaVersion,
  getHbaVersions,
  type HbaFile,
  type HbaRule,
  type HbaStandby,
  type HbaVersion,
} from "../api/client";
import { useApi } from "../hooks/useApi";
import DiffView from "../components/DiffView";
import ErrorAlert from "../components/ErrorAlert";
import HbaEditorDrawer from "./HbaEditorDrawer";
import HbaMatchForm from "./HbaMatchForm";

const { Text, Paragraph } = Typography;

const formatTime = (value: string) => dayjs(value).format("YYYY-MM-DD HH:mm:ss");

export function filterRules(rules: HbaRule[], search: string): HbaRule[] {
  const words = search.toLowerCase().split(/\s+/).filter(Boolean);
  return rules.filter((rule) => {
    const text = [rule.type, ...rule.databases, ...rule.users, rule.address, rule.method, ...(rule.options ?? []), rule.comment]
      .join(" ")
      .toLowerCase();
    return words.every((word) => text.includes(word));
  });
}

/** The commands that bring the rules of the coordinator to the standby. */
export function copyCommands(coordinatorPath: string, standby: HbaStandby): string[] {
  return [
    `scp ${coordinatorPath} ${standby.host}:${standby.path}`,
    `ssh ${standby.host} "$GPHOME/bin/pg_ctl reload -D ${standby.dataDir}"`,
  ];
}

function StandbyNotice({ standby, coordinatorPath }: { standby: HbaStandby; coordinatorPath: string }) {
  if (!standby.configured) return null;
  if (standby.error) {
    return (
      <Alert type="info" showIcon message={`The file of the standby coordinator (${standby.host}) could not be compared`}
        description={`${standby.error}. After a failover the standby uses its own ${standby.path}, so it needs the same rules.`} />
    );
  }
  if (standby.sameRules) return <Text type="secondary">The standby coordinator ({standby.host}) has the same rules.</Text>;
  return (
    <Alert
      type="warning"
      showIcon
      message={`The standby coordinator (${standby.host}) has other rules`}
      description={
        <>
          <Paragraph>
            They come into force after a failover. Command Center does not change the file of the standby. To copy the rules,
            run this on the coordinator host as the owner of the cluster:
          </Paragraph>
          {copyCommands(coordinatorPath, standby).map((command) => (
            <Paragraph key={command} copyable className="mono">{command}</Paragraph>
          ))}
          <Collapse size="small" items={[{ key: "diff", label: "Show the difference (- standby, + coordinator)", children: <DiffView diff={standby.diff ?? ""} /> }]} />
        </>
      }
    />
  );
}

const columns = [
  { title: "Line", dataIndex: "line", width: 64, align: "right" as const },
  { title: "Type", dataIndex: "type", width: 100 },
  { title: "Database", dataIndex: "databases", width: 170, render: (names: string[]) => names.join(", ") },
  { title: "User", dataIndex: "users", width: 200, render: (names: string[]) => names.join(", ") },
  {
    title: "Address",
    dataIndex: "address",
    width: 190,
    render: (address: string | undefined, rule: HbaRule) => address || (rule.type === "local" ? <Text type="secondary">Unix socket</Text> : "–"),
  },
  {
    title: "Method",
    dataIndex: "method",
    width: 300,
    render: (method: string, rule: HbaRule) => (
      <>
        {method && <span className="mono">{[method, ...(rule.options ?? [])].join(" ")}</span>}
        {rule.error && <div><Tag color="error">Not valid</Tag>{rule.error}</div>}
        {rule.warning && <div><Tag color="warning">Wide trust</Tag>{rule.warning}</div>}
      </>
    ),
  },
  {
    title: "Comment",
    dataIndex: "comment",
    render: (comment?: string) => comment && (
      <Paragraph type="secondary" style={{ margin: 0, whiteSpace: "pre-line" }} ellipsis={{ rows: 2, tooltip: comment }}>{comment}</Paragraph>
    ),
  },
];

export default function HbaTab() {
  const [params, setParams] = useSearchParams();
  const file = useApi((signal) => getHba({ signal }), []);
  const standby = useApi((signal) => getHbaStandby({ signal }), []);
  const [matched, setMatched] = useState<number | null>(null);
  const [showVersions, setShowVersions] = useState(false);
  const [draft, setDraft] = useState<{ file: HbaFile; text: string; title: string } | null>(null);

  const search = params.get("rule") ?? "";
  const asFile = params.get("view") === "file";
  const setParam = (name: string, value: string) =>
    setParams((current) => {
      const next = new URLSearchParams(current);
      if (value) next.set(name, value);
      else next.delete(name);
      return next;
    }, { replace: true });

  const reload = () => {
    file.refresh();
    standby.refresh();
  };

  const data = file.data;
  const rules = data ? filterRules(data.rules, search) : [];
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Space wrap>
        <Segmented
          value={asFile ? "file" : "rules"}
          onChange={(value) => setParam("view", value === "file" ? "file" : "")}
          options={[{ label: "Rules", value: "rules" }, { label: "File", value: "file" }]}
        />
        {!asFile && (
          <Input.Search allowClear placeholder="Filter rules" aria-label="Filter rules" style={{ width: 220 }}
            value={search} onChange={(event) => setParam("rule", event.target.value)} />
        )}
        <Button icon={<ReloadOutlined />} loading={file.loading || file.refreshing} onClick={reload}>Refresh</Button>
        {data?.editable && (
          <>
            <Button type="primary" icon={<EditOutlined />} onClick={() => setDraft({ file: data, text: data.content, title: "Edit pg_hba.conf" })}>Edit</Button>
            <Button icon={<HistoryOutlined />} onClick={() => setShowVersions(true)}>Old versions</Button>
          </>
        )}
      </Space>
      {data && (
        <Text type="secondary">
          <span className="mono">{data.path}</span> on the coordinator, changed {formatTime(data.modifiedAt)}, loaded by the server {formatTime(data.loadedAt)}.
          {!data.editable && " Read-only: editing is off in the config file (hba_editor.enabled)."}
        </Text>
      )}

      <ErrorAlert error={file.error} />
      {data?.interrupted && (
        <Alert type="warning" showIcon message="A save was interrupted" description="Command Center puts the old file back. Refresh in a moment; if this stays, see the server log." />
      )}
      {data && data.errors.length > 0 && (
        <Alert type="error" showIcon message="The server cannot use this file"
          description={<>
            {data.errors.map((item) => <div key={`${item.line}-${item.text}`}>Line {item.line}: {item.text}</div>)}
            <div>It keeps the rules it loaded before, and it will not start with this file.</div>
          </>} />
      )}
      {data?.notLoaded && data.errors.length === 0 && (
        <Alert type="warning" showIcon message="The server does not use the last change yet"
          description={<>The file was changed after the server loaded it. Run <span className="mono">gpstop -u</span> on the coordinator host to load it.</>} />
      )}
      {data && standby.data && <StandbyNotice standby={standby.data} coordinatorPath={data.path} />}
      {standby.error && !file.error && (
        <Alert type="info" showIcon message="The standby coordinator could not be checked" description={standby.error.message} />
      )}

      <Card size="small" title="Which rule matches a connection?">
        <HbaMatchForm file={data?.hash} onMatch={setMatched} />
      </Card>

      {asFile ? (
        <Card size="small"><pre className="mono" tabIndex={0} aria-label="Text of pg_hba.conf" style={{ margin: 0, overflow: "auto" }}>{data?.content}</pre></Card>
      ) : (
        <Table<HbaRule>
          rowKey="line"
          size="small"
          columns={columns}
          dataSource={rules}
          loading={file.loading}
          pagination={false}
          scroll={{ x: 1150 }}
          rowClassName={(rule) => (rule.line === matched ? "hba-matched" : "")}
          onRow={(rule) => (rule.line === matched ? { "aria-current": true } : {})}
          locale={{ emptyText: file.error ? "The file could not be read" : search ? "No rule contains this text" : "The file has no rules: nobody can connect" }}
        />
      )}

      {showVersions && data && (
        <VersionsDrawer
          onClose={() => setShowVersions(false)}
          onRestore={(text, title) => { setShowVersions(false); setDraft({ file: data, text, title }); }}
        />
      )}
      {draft && (
        <HbaEditorDrawer
          file={draft.file}
          initial={draft.text}
          title={draft.title}
          onClose={() => setDraft(null)}
          onSaved={() => { setDraft(null); reload(); }}
          onStale={() => { setDraft(null); reload(); }}
        />
      )}
    </Space>
  );
}

function VersionsDrawer({ onClose, onRestore }: { onClose: () => void; onRestore: (text: string, title: string) => void }) {
  const versions = useApi((signal) => getHbaVersions({ signal }), []);
  const [opening, setOpening] = useState<string | null>(null);

  const open = async (version: HbaVersion) => {
    setOpening(version.id);
    try {
      const { content } = await getHbaVersion(version.id);
      onRestore(content, `Restore the file from before ${formatTime(version.replacedAt)}`);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
      setOpening(null);
    }
  };

  return (
    <Drawer open width={560} title="Old versions of pg_hba.conf" onClose={onClose}>
      <Paragraph type="secondary">
        Each entry is the whole file as it was before a change made here. Opening one changes nothing until you review and save it.
      </Paragraph>
      <ErrorAlert error={versions.error} />
      <Table<HbaVersion>
        rowKey="id"
        size="small"
        loading={versions.loading}
        dataSource={versions.data?.versions ?? []}
        pagination={{ pageSize: 20, hideOnSinglePage: true }}
        locale={{ emptyText: versions.error ? "The versions could not be read" : "No change was made here yet" }}
        columns={[
          { title: "Used until", dataIndex: "replacedAt", render: formatTime },
          { title: "Replaced by", dataIndex: "replacedBy" },
          {
            title: "",
            align: "right",
            render: (_, version) => (
              <Button size="small" loading={opening === version.id} onClick={() => void open(version)}>Open to restore</Button>
            ),
          },
        ]}
      />
    </Drawer>
  );
}
