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
import { Alert, Button, Card, Checkbox, Collapse, DatePicker, Form, Input, InputNumber, Popconfirm, Progress, Radio, Select, Space, Statistic, Table, Tag, Typography, message } from "antd";
import { CheckCircleOutlined, CloseCircleOutlined, InfoCircleOutlined, QuestionCircleOutlined, WarningOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { useSearchParams } from "react-router-dom";
import {
  finishExpansion,
  getResize,
  getResizeChecks,
  getResizeTables,
  previewResize,
  startResize,
  type ExpandRequest,
  type HostFinding,
  type MoveOptions,
  type MoveTable,
  type MoveTableRef,
  type MoveTableStatus,
  type ResizeCheck,
  type ResizePreview,
  type ResizeRequest,
  type ResizeSegment,
  type ResizeState,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import OperationHistory from "../components/OperationHistory";
import OperationPanel from "../components/OperationPanel";
import StartOperationModal, { OperationsNotice } from "../components/StartOperationModal";
import { formatBytes, formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { useOperations } from "../hooks/useOperations";
import { expandProblem, parseHosts, phaseNotice } from "./resizeText";

const { Text, Paragraph } = Typography;

const KINDS = ["expand", "expand-continue", "expand-rollback", "redistribute", "shrink", "shrink-continue", "shrink-cleanup"];
const MOVABLE = ["ready", "started", "stopped"];

/** What a modal previews and starts. */
interface Plan {
  title: string;
  okText: string;
  danger?: boolean;
  request: ResizeRequest;
}

/** Adds segments to the cluster, moves the tables to them, and removes segments. */
export default function ResizeTab({ active, onChanged }: {
  active: boolean;
  /** Called when the segments may be other ones. */
  onChanged: () => void;
}) {
  const canChange = useCan("admin");
  const canSeeTables = useCan("operate");
  const operations = useOperations(KINDS);
  const running = operations.active;
  const { data: state, loading, error, refresh } = useApi((signal) => getResize({ signal }), [], active ? (running ? 5000 : 30000) : 0);
  const checks = useApi((signal) => getResizeChecks({ signal }), []);
  const [shown, setShown] = useState("");
  const [plan, setPlan] = useState<Plan | null>(null);
  const [first, setFirst] = useState<MoveTableRef[]>([]);

  const changed = () => {
    refresh();
    checks.refresh();
    operations.refresh();
    onChanged();
  };
  const finish = async () => {
    try {
      await finishExpansion();
      message.success("The expansion is finished.");
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
    changed();
  };

  if (!state) return error ? <ErrorAlert error={error} /> : <Card loading={loading} />;

  const panel = running?.id ?? shown;
  const busy = Boolean(running) || state.busy !== "";
  const notice = busy ? null : phaseNotice(state);
  const movable = !busy && MOVABLE.includes(state.phase);
  const shrinking = state.utility === "gpshrink";

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      <ErrorAlert error={operations.error} />
      {canChange && <OperationsNotice status={operations.status} />}
      <Card>
        <Space size={48} wrap>
          <Statistic title="Primary segments" value={state.primaries} />
          <Statistic title="Segment hosts" value={state.hosts.length} />
          <Statistic title="Mirrors" value={state.mirrored ? "Yes" : "No"} />
        </Space>
      </Card>

      {panel && (
        <Card title={running ? "Running now" : "Last operation"} extra={!running && <Button size="small" onClick={() => setShown("")}>Close</Button>}>
          <OperationPanel id={panel} onFinished={(op) => { setShown(op.id); changed(); }} />
        </Card>
      )}
      {!running && state.busy && <Alert type="info" showIcon message="Something else runs" description={state.busy} />}

      {notice && (
        <Alert
          type={notice.type}
          showIcon
          message={notice.title}
          description={
            <Space direction="vertical" size={8} style={{ width: "100%" }}>
              {notice.text}
              {movable && state.progress && <MoveProgress state={state} />}
              {canChange && <NextAction state={state} canFinish={operations.status?.enabled ?? false} onPlan={setPlan} onFinish={finish} />}
            </Space>
          }
        />
      )}

      {movable && canChange && (
        <Card title={shrinking ? "Go on with the shrink" : "Move the tables"}>
          <MoveForm
            shrink={shrinking}
            first={first}
            okText="Check and preview"
            onSubmit={(move) => setPlan(shrinking
              ? { title: "Go on with the shrink", okText: "Go on", danger: true, request: { action: "shrink-continue", move } }
              : { title: "Move the tables to all segments", okText: "Start", request: { action: "redistribute", move } })}
          />
        </Card>
      )}

      {state.progress && canSeeTables && (
        <MoveTables active={active} running={Boolean(running)} first={first} onFirst={movable && canChange && !shrinking ? setFirst : undefined} />
      )}

      {state.phase === "none" && !busy && (canChange
        ? (
          <>
            <ExpandCard state={state} onPlan={setPlan} />
            <ShrinkCard state={state} onPlan={setPlan} />
          </>
        )
        : <Alert type="info" showIcon message="Only admins can change the size of the cluster." />)}

      <ChecksCard checks={checks.data?.checks ?? null} loading={checks.loading || checks.refreshing} error={checks.error} refresh={checks.refresh} />
      <Card title="Earlier operations">
        <OperationHistory operations={operations.operations} loading={operations.loading} />
      </Card>

      {plan && (
        <StartOperationModal<ResizePreview>
          title={plan.title}
          okText={plan.okText}
          danger={plan.danger}
          status={operations.status}
          previewKey={JSON.stringify(plan.request)}
          loadPreview={(signal) => previewResize(plan.request, { signal })}
          details={(preview) => <PreviewDetails preview={preview} request={plan.request} />}
          start={(start) => startResize({ ...plan.request, ...start })}
          onStarted={(op) => {
            setPlan(null);
            setFirst([]);
            setShown(op.id);
            operations.refresh();
            refresh();
          }}
          onClose={() => setPlan(null)}
        />
      )}
    </Space>
  );
}

function NextAction({ state, canFinish, onPlan, onFinish }: { state: ResizeState; canFinish: boolean; onPlan: (plan: Plan) => void; onFinish: () => Promise<void> }) {
  const shrink = state.utility === "gpshrink";
  if (shrink && (state.phase === "complete" || state.phase === "setup-failed")) {
    return (
      <Button onClick={() => onPlan({ title: "Remove the records of the shrink", okText: "Remove", request: { action: "shrink-cleanup" } })}>
        Remove the records…
      </Button>
    );
  }
  switch (state.phase) {
    case "setup-failed":
      return (
        <Button danger onClick={() => onPlan({ title: "Roll back the failed setup", okText: "Roll back", danger: true, request: { action: "expand-rollback" } })}>
          Roll back…
        </Button>
      );
    case "setup-half":
      return (
        <Button type="primary" onClick={() => onPlan({ title: "Go on with the setup", okText: "Go on", request: { action: "expand-continue" } })}>
          Go on with the setup…
        </Button>
      );
    case "complete":
      return (
        <Popconfirm
          title="Finish the expansion?"
          description="This removes the schema gpexpand with the list of the moved tables. Your tables stay as they are."
          okText="Finish"
          disabled={!canFinish}
          onConfirm={onFinish}
        >
          <Button type="primary" disabled={!canFinish}>Finish the expansion</Button>
        </Popconfirm>
      );
    default:
      return null;
  }
}

function MoveProgress({ state }: { state: ResizeState }) {
  const progress = state.progress;
  if (!progress || progress.tables === 0) return null;
  const share = progress.bytes > 0 ? progress.bytesDone / progress.bytes : progress.tablesDone / progress.tables;
  return (
    <div style={{ maxWidth: 480 }}>
      <Progress percent={Math.floor(share * 100)} />
      {progress.tablesDone.toLocaleString()} of {progress.tables.toLocaleString()} tables, {formatBytes(progress.bytesDone)} of {formatBytes(progress.bytes)}
    </div>
  );
}

function ExpandCard({ state, onPlan }: { state: ResizeState; onPlan: (plan: Plan) => void }) {
  const perHost = Math.max(1, Math.round(state.primaries / Math.max(1, state.hosts.length)));
  const [hosts, setHosts] = useState("");
  const [request, setRequest] = useState<ExpandRequest>({
    newHosts: [], perNewHost: perHost, perHost: 0, mirroring: "group", primaryDirs: [], mirrorDirs: [],
  });
  const change = (part: Partial<ExpandRequest>) => setRequest((current) => ({ ...current, ...part }));
  const full = { ...request, newHosts: parseHosts(hosts) };
  const problem = expandProblem(full);
  return (
    <Card title="Add segments">
      <Paragraph type="secondary">
        This has two steps. First the new segments are created; nobody can change tables meanwhile. Then the tables are moved to them, in parts
        and at a time that you choose. A new host needs the same Cloudberry packages, the account of the database owner and SSH without a password;
        the check says what is missing.
      </Paragraph>
      <Form layout="vertical" style={{ maxWidth: 720 }} onFinish={() => onPlan({ title: "Add segments", okText: "Add segments", request: { action: "expand", expand: full } })}>
        <Form.Item label="New hosts" htmlFor="resize-hosts" extra="One name per line, as the other hosts know them. Leave it empty to use only the present hosts.">
          <Input.TextArea id="resize-hosts" value={hosts} autoSize={{ minRows: 2, maxRows: 8 }} spellCheck={false} onChange={(event) => setHosts(event.target.value)} />
        </Form.Item>
        <Space size={24} wrap align="start">
          <Form.Item label="Primaries on each new host" htmlFor="resize-new">
            <InputNumber id="resize-new" min={1} max={128} precision={0} value={request.perNewHost} onChange={(value) => change({ perNewHost: value ?? 0 })} />
          </Form.Item>
          <Form.Item label="Primaries to add on each present host" htmlFor="resize-present">
            <InputNumber id="resize-present" min={0} max={128} precision={0} value={request.perHost} onChange={(value) => change({ perHost: value ?? 0 })} />
          </Form.Item>
          {state.mirrored && (
            <Form.Item label="Mirrors" extra={request.mirroring === "group" ? "All mirrors of a host are on one other host." : "The mirrors of a host are on different hosts."}>
              <Radio.Group value={request.mirroring} onChange={(event) => change({ mirroring: event.target.value })}
                options={[{ value: "group", label: "Grouped" }, { value: "spread", label: "Spread" }]} />
            </Form.Item>
          )}
        </Space>
        <Collapse
          size="small"
          style={{ marginBottom: 16 }}
          items={[{
            key: "dirs",
            label: "Data directories",
            children: (
              <>
                <Directories id="resize-primary-dirs" label="For primaries" present={state.primaryDirs} onChange={(primaryDirs) => change({ primaryDirs })} />
                {state.mirrored && <Directories id="resize-mirror-dirs" label="For mirrors" present={state.mirrorDirs} onChange={(mirrorDirs) => change({ mirrorDirs })} />}
              </>
            ),
          }]}
        />
        <Space wrap>
          <Button type="primary" htmlType="submit" disabled={problem !== ""}>Check and preview</Button>
          {problem && <Text type="secondary">{problem}</Text>}
        </Space>
      </Form>
    </Card>
  );
}

function Directories({ id, label, present, onChange }: { id: string; label: string; present: string[]; onChange: (dirs: string[]) => void }) {
  return (
    <Form.Item label={label} htmlFor={id} extra="One per line. Leave it empty for the directories in use now.">
      <Input.TextArea id={id} placeholder={present.join("\n")} autoSize={{ minRows: 1, maxRows: 6 }} spellCheck={false}
        onChange={(event) => onChange(event.target.value.split(/\s+/).filter(Boolean))} />
    </Form.Item>
  );
}

function ShrinkCard({ state, onPlan }: { state: ResizeState; onPlan: (plan: Plan) => void }) {
  const [target, setTarget] = useState<number | null>(null);
  if (!state.canShrink) {
    return (
      <Card title="Remove segments">
        <Alert
          type="warning"
          showIcon
          message="This Cloudberry version cannot remove segments safely"
          description={
            <>
              Its <code>gpshrink</code> can remove segments that still have rows: when the time limit is over, when a table could not be moved, or when
              somebody created a table meanwhile. Those rows are lost. Command Center offers this again when the installed <code>gpshrink</code> checks
              that the segments are empty. Until then, set up a smaller cluster and load a backup with <code>gprestore --resize-cluster</code>.
            </>
          }
        />
      </Card>
    );
  }
  if (state.primaries < 2) return null;
  return (
    <Card title="Remove segments">
      <Paragraph type="secondary">
        The tables are moved to the segments that stay, and then the others leave the cluster. gpshrink always removes the segments that were added
        last. The preview shows which ones, and if the data fits on the rest.
      </Paragraph>
      <Form.Item label="Primaries to keep" htmlFor="resize-target" layout="vertical" extra={`Now: ${state.primaries}`}>
        <InputNumber id="resize-target" min={1} max={state.primaries - 1} precision={0} value={target} onChange={setTarget} />
      </Form.Item>
      <MoveForm
        shrink
        first={[]}
        disabled={target === null}
        okText="Check and preview"
        onSubmit={(move) => target !== null && onPlan({
          title: `Shrink to ${target} primaries`, okText: "Shrink", danger: true, request: { action: "shrink", target, move },
        })}
      />
    </Card>
  );
}

function MoveForm({ shrink, first, disabled, okText, onSubmit }: {
  shrink: boolean;
  first: MoveTableRef[];
  disabled?: boolean;
  okText: string;
  onSubmit: (move: MoveOptions) => void;
}) {
  const [jobs, setJobs] = useState(2);
  const [analyze, setAnalyze] = useState(true);
  const [order, setOrder] = useState<MoveOptions["order"]>("smallest");
  const [until, setUntil] = useState<Dayjs | null>(null);
  const morning = dayjs().hour(6).minute(0).second(0);
  return (
    <Form layout="vertical" onFinish={() => onSubmit({ jobs, analyze, order, until: until?.toISOString(), first })}>
      <Space size={24} wrap align="start" style={{ display: "flex" }}>
        <Form.Item label="Tables at a time" htmlFor={`jobs-${shrink}`} extra="More is faster, but needs more space and leaves less for queries.">
          <InputNumber id={`jobs-${shrink}`} min={1} max={96} precision={0} value={jobs} onChange={(value) => setJobs(value ?? 1)} />
        </Form.Item>
        <Form.Item label="Stop at" htmlFor={`until-${shrink}`} extra="Tables that are left wait for the next run.">
          <DatePicker
            id={`until-${shrink}`}
            showTime={{ format: "HH:mm" }}
            format="YYYY-MM-DD HH:mm"
            placeholder="No limit"
            value={until}
            onChange={setUntil}
            minDate={dayjs()}
            presets={[
              { label: "In 1 hour", value: dayjs().add(1, "hour") },
              { label: "In 4 hours", value: dayjs().add(4, "hour") },
              { label: "At 6 in the morning", value: morning.isAfter(dayjs()) ? morning : morning.add(1, "day") },
            ]}
          />
        </Form.Item>
        {!shrink && (
          <Form.Item label="Order" extra={first.length > 0 ? `${first.length} chosen tables go first.` : "Choose tables in the list below to move them first."}>
            <Radio.Group value={order} onChange={(event) => setOrder(event.target.value)}
              options={[{ value: "smallest", label: "Smallest first" }, { value: "largest", label: "Largest first" }]} />
          </Form.Item>
        )}
        <Form.Item label="Statistics">
          <Checkbox checked={analyze} onChange={(event) => setAnalyze(event.target.checked)}>Analyze each moved table</Checkbox>
        </Form.Item>
      </Space>
      <Button type="primary" htmlType="submit" disabled={disabled}>{okText}</Button>
    </Form>
  );
}

function PreviewDetails({ preview, request }: { preview: ResizePreview; request: ResizeRequest }) {
  const goes = request.action === "shrink" || request.action === "shrink-continue" || request.action === "expand-rollback";
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      {preview.findings.length > 0 && (
        <Table<HostFinding>
          size="small"
          pagination={false}
          rowKey={(finding) => finding.text + finding.hosts.join()}
          dataSource={preview.findings}
          columns={[
            {
              title: "Host check", width: 120,
              render: (_, { level }) => level === "error"
                ? <Tag color="error" icon={<CloseCircleOutlined />}>Error</Tag>
                : <Tag color="warning" icon={<WarningOutlined />}>Warning</Tag>,
            },
            { title: "Hosts", width: 140, render: (_, { hosts }) => hosts.length > 4 ? `${hosts.slice(0, 3).join(", ")} and ${hosts.length - 3} more` : hosts.join(", ") },
            { title: "Details", render: (_, { text, fix }) => <>{text} <Text type="secondary">{fix}</Text></> },
          ]}
        />
      )}
      {request.action === "expand" && preview.findings.length === 0 && <Text><CheckCircleOutlined /> The checks of the hosts found no problem.</Text>}
      {preview.segments.length > 0 && (
        <Table<ResizeSegment>
          size="small"
          rowKey="dbid"
          dataSource={preview.segments}
          pagination={preview.segments.length > 10 ? { pageSize: 10, showSizeChanger: false } : false}
          scroll={{ x: 620 }}
          columns={[
            { title: goes ? "Segment that goes" : "New segment", width: 160, render: (_, s) => `Content ${s.content}, ${s.preferredRole === "p" ? "primary" : "mirror"}` },
            { title: "Host", dataIndex: "hostname", width: 140 },
            { title: "Port", dataIndex: "port", width: 80 },
            { title: "Data directory", dataIndex: "datadir" },
          ]}
        />
      )}
      {preview.space.length > 0 && (
        <Table
          size="small"
          rowKey={(space) => `${space.host}:${space.mount}`}
          dataSource={preview.space}
          pagination={preview.space.length > 10 ? { pageSize: 10, showSizeChanger: false } : false}
          columns={[
            { title: "Host", dataIndex: "host", width: 160 },
            { title: "File system", dataIndex: "mount" },
            { title: "Space needed, about", dataIndex: "need", width: 170, align: "right", render: (bytes: number) => formatBytes(bytes) },
            { title: "Free", dataIndex: "free", width: 120, align: "right", render: (bytes: number) => formatBytes(bytes) },
          ]}
        />
      )}
    </Space>
  );
}

const STATUSES: Record<MoveTableStatus, { label: string; color: string }> = {
  waiting: { label: "Waiting", color: "default" },
  running: { label: "Moving", color: "processing" },
  done: { label: "Moved", color: "success" },
  dropped: { label: "Dropped", color: "default" },
};

const tableKey = (table: MoveTableRef) => `${table.oid}:${table.database}`;

function MoveTables({ active, running, first, onFirst }: {
  active: boolean;
  running: boolean;
  first: MoveTableRef[];
  /** Lets the user choose tables that move first. */
  onFirst?: (tables: MoveTableRef[]) => void;
}) {
  const [params, setParams] = useSearchParams();
  const status = params.get("move_status") ?? "";
  const search = params.get("move_search") ?? "";
  const [paging, setPaging] = useState({ page: 1, pageSize: 20 });
  const { data, error } = useApi(
    async (signal) => ({ ...await getResizeTables({ status, search, ...paging }, { signal }), status, search, paging }),
    [status, search, paging],
    active && running ? 5000 : 0,
  );
  // useApi keeps the old rows while it loads others.
  const current = data && data.status === status && data.search === search && data.paging === paging ? data : null;
  const setFilter = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
    setPaging((previous) => ({ ...previous, page: 1 }));
  };
  return (
    <Card title="Tables">
      <Space direction="vertical" style={{ width: "100%" }}>
        <ErrorAlert error={error} />
        <Space wrap>
          <Select aria-label="Status" value={status} style={{ width: 140 }} onChange={(value) => setFilter("move_status", value)}
            options={[{ value: "", label: "All" }, ...Object.entries(STATUSES).map(([value, { label }]) => ({ value, label }))]} />
          <Input.Search aria-label="Search tables" placeholder="Database or table" allowClear defaultValue={search} style={{ width: 260 }}
            onSearch={(value) => setFilter("move_search", value.trim())} />
          {onFirst && first.length > 0 && (
            <>
              <Text>{first.length} chosen to move first</Text>
              <Button size="small" onClick={() => onFirst([])}>Clear</Button>
            </>
          )}
        </Space>
        <Table<MoveTable>
          size="small"
          rowKey={tableKey}
          dataSource={current?.tables ?? []}
          loading={!current && !error}
          scroll={{ x: 760 }}
          locale={{ emptyText: status || search ? "No table matches the filters." : "There are no tables to move." }}
          pagination={{
            current: paging.page, pageSize: paging.pageSize, total: current?.total ?? 0, showSizeChanger: true,
            onChange: (page, pageSize) => setPaging({ page, pageSize }),
          }}
          rowSelection={onFirst && {
            preserveSelectedRowKeys: true,
            selectedRowKeys: first.map(tableKey),
            getCheckboxProps: (table) => ({ disabled: table.status !== "waiting" }),
            onSelect: (table, selected) => onFirst(selected
              ? [...first, { database: table.database, oid: table.oid }]
              : first.filter((other) => tableKey(other) !== tableKey(table))),
            hideSelectAll: true,
          }}
          columns={[
            { title: "Database", dataIndex: "database", width: 160 },
            { title: "Table", dataIndex: "name" },
            { title: "Status", dataIndex: "status", width: 110, render: (value: MoveTableStatus) => <Tag color={STATUSES[value]?.color}>{STATUSES[value]?.label ?? "—"}</Tag> },
            { title: "Size", dataIndex: "bytes", width: 110, align: "right", render: (bytes: number) => formatBytes(bytes) },
            { title: "Took", dataIndex: "seconds", width: 100, align: "right", render: (seconds: number | null) => (seconds === null ? "—" : formatDuration(seconds)) },
          ]}
        />
      </Space>
    </Card>
  );
}

const CHECKS: Record<ResizeCheck["state"], { label: string; color: string; icon: JSX.Element }> = {
  ok: { label: "OK", color: "success", icon: <CheckCircleOutlined /> },
  warning: { label: "To do", color: "warning", icon: <WarningOutlined /> },
  unknown: { label: "Unknown", color: "default", icon: <QuestionCircleOutlined /> },
  info: { label: "Note", color: "default", icon: <InfoCircleOutlined /> },
};

function ChecksCard({ checks, loading, error, refresh }: { checks: ResizeCheck[] | null; loading: boolean; error: Error | null; refresh: () => void }) {
  return (
    <Card title="What depends on the segments" extra={<Button size="small" loading={loading} onClick={refresh}>Check again</Button>}>
      <ErrorAlert error={error} />
      <Table<ResizeCheck>
        size="small"
        rowKey={(check) => check.title + check.text}
        dataSource={checks ?? []}
        loading={!checks && loading}
        pagination={false}
        showHeader={false}
        columns={[
          { width: 110, render: (_, { state }) => <Tag color={CHECKS[state].color} icon={CHECKS[state].icon}>{CHECKS[state].label}</Tag> },
          { dataIndex: "title", width: 220 },
          { dataIndex: "text" },
        ]}
      />
    </Card>
  );
}
