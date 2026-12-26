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

import { Table, Typography } from "antd";
import dayjs from "dayjs";
import type { Operation, OperationState } from "../api/client";
import { formatDuration } from "../format";
import OperationPanel, { OperationStateTag, operationSeconds } from "./OperationPanel";

const { Text } = Typography;

const columns = [
  { title: "Started", dataIndex: "started", width: 170, render: (value: string) => dayjs(value).format("YYYY-MM-DD HH:mm:ss") },
  { title: "Operation", dataIndex: "title", width: 240 },
  { title: "Target", dataIndex: "target", width: 220, ellipsis: true },
  { title: "Result", dataIndex: "state", width: 130, render: (state: OperationState) => <OperationStateTag state={state} /> },
  { title: "Time", key: "time", width: 100, render: (_: unknown, op: Operation) => formatDuration(operationSeconds(op)) },
  { title: "Started by", dataIndex: "user", width: 140, render: (user: string) => user || "Command Center" },
  { title: "Reason", dataIndex: "reason", ellipsis: true, render: (reason: string) => reason || <Text type="secondary">—</Text> },
];

/** Earlier operations. A click shows the steps and the output of one. */
export default function OperationHistory({ operations, loading }: { operations: Operation[]; loading: boolean }) {
  return (
    <Table<Operation>
      size="small"
      rowKey="id"
      columns={columns}
      dataSource={operations}
      loading={loading}
      locale={{ emptyText: "Nothing was run from Command Center yet." }}
      pagination={{ pageSize: 10, hideOnSinglePage: true }}
      scroll={{ x: 1100 }}
      expandable={{ expandRowByClick: true, expandedRowRender: (op) => <OperationPanel id={op.id} /> }}
    />
  );
}
