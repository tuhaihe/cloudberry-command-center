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

import { useState, type ReactNode } from "react";
import { Alert, Button, Card, Collapse, Descriptions, Space, Table, Tag, Typography } from "antd";
import { Link } from "react-router-dom";
import { getRecovery, type RecoverySegment, type RecoveryState } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import OperationHistory from "../components/OperationHistory";
import OperationPanel from "../components/OperationPanel";
import { OperationsNotice } from "../components/StartOperationModal";
import { formatBytes } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { useOperations } from "../hooks/useOperations";
import { CreateStandbyModal, RebalanceModal, RecoverModal, StartStandbyModal } from "./RecoveryModals";

const { Paragraph, Text } = Typography;

const KINDS = ["segment-recovery", "segment-rebalance", "standby-coordinator"];
const MODALS = { recover: RecoverModal, rebalance: RebalanceModal, startStandby: StartStandbyModal, createStandby: CreateStandbyModal };

const segments = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

export interface SegmentVerdict {
  type: "success" | "info" | "warning" | "error";
  title: string;
  text: string;
  action?: "recover" | "rebalance";
}

/** Says what the segments need next. Only one thing at a time: recover, wait, rebalance. */
export function segmentVerdict(state: RecoveryState): SegmentVerdict {
  const { down, notInSync, switched } = state;
  if (down.length > 0) {
    return {
      type: "error",
      title: segments(down.length, "segment is down", "segments are down"),
      text: "Queries still work with the other copies, but a second failure of the same data would stop the cluster.",
      action: "recover",
    };
  }
  if (!state.mirrored) {
    return {
      type: "info",
      title: "This cluster has no mirrors",
      text: "There is no second copy of the data, so a failed segment cannot be recovered here. Repair its host and restart the cluster.",
    };
  }
  if (notInSync.length > 0) {
    return {
      type: "warning",
      title: segments(notInSync.length, "mirror is still catching up", "mirrors are still catching up"),
      text: "Nothing to do. Wait until all mirrors are in sync.",
    };
  }
  if (switched.length > 0) {
    return {
      type: "warning",
      title: segments(switched.length, "segment runs", "segments run") + " in the switched role",
      text: "All data is safe, but some hosts do more work than others. A rebalance fixes that. It interrupts running queries, so choose a quiet time.",
      action: "rebalance",
    };
  }
  return { type: "success", title: "All segments are up, in sync and in their preferred role", text: "Nothing to do." };
}

export type StandbyHealth = "none" | "receiving" | "catching-up" | "stopped";

export function standbyHealth(state: RecoveryState): StandbyHealth {
  if (!state.standby) return "none";
  if (state.standbyStream?.state === "streaming") return "receiving";
  return state.standbyStream ? "catching-up" : "stopped";
}

const STANDBY: Record<StandbyHealth, { color: string; label: string }> = {
  none: { color: "orange", label: "Not configured" },
  receiving: { color: "green", label: "Receives all changes" },
  "catching-up": { color: "orange", label: "Catching up" },
  stopped: { color: "red", label: "Does not receive changes" },
};

const columns = [
  { title: "Segment", dataIndex: "content", width: 90 },
  {
    title: "Preferred role", dataIndex: "preferredRole", width: 130,
    render: (role: string) => (role === "p" ? "Primary" : "Mirror"),
  },
  { title: "Host", key: "host", render: (_: unknown, segment: RecoverySegment) => `${segment.host}:${segment.port}` },
  { title: "Data directory", dataIndex: "dataDir" },
];

function CoordinatorLost({ standby }: { standby: RecoverySegment | null }) {
  return (
    <>
      <Paragraph>
        Command Center runs on the coordinator host, so it cannot do this when that host is lost. A standby must be activated on its own host:
      </Paragraph>
      <ol style={{ paddingInlineStart: 20 }}>
        <li>Make sure that the old coordinator is stopped and stays stopped. Two active coordinators damage the cluster.</li>
        <li>
          Log in to {standby ? <Text code>{standby.host}</Text> : "the standby host"} as the database owner and run:
          {standby ? (
            <Paragraph copyable className="mono" style={{ margin: "4px 0", overflowWrap: "anywhere" }}>
              {`PGPORT=${standby.port} COORDINATOR_DATA_DIRECTORY=${standby.dataDir} gpactivatestandby -d ${standby.dataDir}`}
            </Paragraph>
          ) : <Paragraph>There is no standby now. Without one, a lost coordinator can only come back from a copy of its data directory.</Paragraph>}
        </li>
        <li>Point clients to the new coordinator, and start Command Center on that host.</li>
        <li>Come back here and create a new standby.</li>
      </ol>
    </>
  );
}

export default function RecoveryTab() {
  const { status, operations, active, loading, error: operationsError, refresh: refreshOperations } = useOperations(KINDS);
  const { data: state, error, refresh } = useApi((signal) => getRecovery({ signal }), [], () => (active ? 3000 : 15000));
  const [open, setOpen] = useState<keyof typeof MODALS | null>(null);
  const [started, setStarted] = useState("");
  const canChange = useCan("admin");
  const shown = active?.id || started;
  const Modal = open && MODALS[open];
  const button = (modal: keyof typeof MODALS, label: string, primary = false): ReactNode =>
    canChange && <Button type={primary ? "primary" : "default"} disabled={active !== null} onClick={() => setOpen(modal)}>{label}</Button>;

  const verdict = state && segmentVerdict(state);
  const health = state && standbyHealth(state);
  const lag = state?.standbyStream?.lagBytes;

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      <ErrorAlert error={operationsError} />
      <OperationsNotice status={status} />
      {!canChange && <Text type="secondary">You can see the state here. Only an administrator can start a recovery.</Text>}
      {shown && (
        <Card title={active ? "Running now" : "Last operation"}>
          <OperationPanel id={shown} onFinished={() => { refreshOperations(); refresh(); }} />
        </Card>
      )}
      <Card title="Segments" loading={!state && !error}>
        {!state && <Text type="secondary">The state of the segments is not known.</Text>}
        {state && verdict && (
          <Space direction="vertical" size={12} style={{ width: "100%" }}>
            <Alert
              type={verdict.type}
              showIcon
              message={verdict.title}
              description={<>{verdict.text}{" "}{state.notInSync.length > 0 && <Link to="/cluster?tab=replication">Show replication</Link>}</>}
              action={verdict.action === "recover"
                ? button("recover", "Recover…", true)
                : verdict.action === "rebalance" && button("rebalance", "Rebalance…", true)}
            />
            {state.down.length > 0 && (
              <Table<RecoverySegment> size="small" rowKey="dbid" columns={columns} dataSource={state.down} scroll={{ x: 700 }}
                pagination={{ pageSize: 10, hideOnSinglePage: true }} />
            )}
          </Space>
        )}
      </Card>
      <Card
        title="Standby coordinator"
        loading={!state && !error}
        extra={state && (
          <Space>
            {health === "stopped" && button("startStandby", "Start…", true)}
            {button("createStandby", state.standby ? "Create again…" : "Create…", health === "none")}
          </Space>
        )}
      >
        {!state && <Text type="secondary">The state of the standby is not known.</Text>}
        {state && health && (
          <Space direction="vertical" size={12} style={{ width: "100%" }}>
            <Descriptions
              size="small"
              column={{ xs: 1, md: 2, xl: 4 }}
              items={[
                { key: "state", label: "State", children: <Tag color={STANDBY[health].color}>{STANDBY[health].label}</Tag> },
                ...(state.standby ? [
                  { key: "host", label: "Host", children: `${state.standby.host}:${state.standby.port}` },
                  { key: "dir", label: "Data directory", children: state.standby.dataDir },
                  { key: "lag", label: "Behind", children: lag === null || lag === undefined ? "—" : formatBytes(Math.max(0, lag)) },
                ] : []),
              ]}
            />
            {health === "none" && <Text>When the coordinator host is lost, nothing can take over. Create a standby on another host.</Text>}
            <Collapse
              size="small"
              items={[{ key: "lost", label: "What to do when the coordinator host is lost", children: <CoordinatorLost standby={state.standby} /> }]}
            />
          </Space>
        )}
      </Card>
      <Card title="History">
        <OperationHistory operations={operations} loading={loading && operations.length === 0} />
      </Card>
      {Modal && state && (
        <Modal
          state={state}
          status={status}
          onStarted={(operation) => { setOpen(null); setStarted(operation.id); refreshOperations(); }}
          onClose={() => setOpen(null)}
        />
      )}
    </Space>
  );
}
