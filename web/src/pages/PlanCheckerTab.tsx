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

import { useMemo, useState } from "react";
import { Alert, Button, Card, Input, Space, Table, Tag, Typography, Upload } from "antd";
import { PlayCircleOutlined, UploadOutlined } from "@ant-design/icons";
import PlanText from "../components/PlanText";
import { DiagnosisFindings, findingsSummary } from "../components/QueryDiagnosisPanel";
import { useTheme } from "../contexts/ThemeContext";
import { diagnoseQuery, diagnosisSourceFromPlan } from "../diagnosis";
import { formatDurationNs } from "../format";
import { MAX_PLAN_LENGTH, parsePlan, tooLarge, type ParsedPlan, type PlanNode, type PlanParseResult } from "../planChecker";
import { getCodeBlockStyle } from "../theme";

const { Paragraph, Text } = Typography;

/** Above this number the table draws only the rows on screen. */
const VIRTUAL_ROWS = 200;

function PlanNodesTable({ plan }: { plan: ParsedPlan }) {
  const number = (value: number) => value.toLocaleString();
  return (
    <Table
      dataSource={plan.nodes}
      rowKey="id"
      size="small"
      pagination={false}
      virtual={plan.nodes.length > VIRTUAL_ROWS}
      scroll={plan.nodes.length > VIRTUAL_ROWS ? { x: 960, y: 560 } : { x: 960 }}
      columns={[
        {
          title: "Node",
          key: "node",
          width: 330,
          ellipsis: true,
          render: (_: unknown, node: PlanNode) => (
            <span title={node.title} style={{ paddingLeft: Math.min(node.depth, 24) * 12 }}>
              {node.label && <Tag>{node.label}</Tag>}{node.title}
            </span>
          ),
        },
        {
          title: "Slice",
          key: "slice",
          width: 130,
          render: (_: unknown, node: PlanNode) =>
            node.slice === null ? "" : `${node.slice}${node.segments === null ? "" : ` (${node.segments} segments)`}`,
        },
        { title: "Total cost", dataIndex: "totalCost", align: "right" as const, width: 110, render: number },
        { title: "Estimated rows", dataIndex: "rows", align: "right" as const, width: 120, render: number },
        ...(plan.analyzed ? [
          {
            title: "Actual rows",
            key: "actual",
            align: "right" as const,
            width: 130,
            render: (_: unknown, node: PlanNode) => (node.neverExecuted ? "never executed" : node.actual ? number(node.actual.rows) : "—"),
          },
          {
            title: "Loops",
            key: "loops",
            align: "right" as const,
            width: 70,
            render: (_: unknown, node: PlanNode) => (node.actual ? number(node.actual.loops) : "—"),
          },
          {
            title: "Time per loop",
            key: "time",
            align: "right" as const,
            width: 110,
            render: (_: unknown, node: PlanNode) =>
              node.actual?.totalMs == null ? "—" : formatDurationNs(node.actual.totalMs * 1e6),
          },
        ] : []),
      ]}
    />
  );
}

function PlanReport({ plan }: { plan: ParsedPlan }) {
  const { mode } = useTheme();
  const report = useMemo(() => diagnoseQuery(diagnosisSourceFromPlan(plan), null), [plan]);
  const facts = [
    `${plan.nodes.length.toLocaleString()} nodes`,
    plan.optimizer && `Optimizer: ${plan.optimizer}`,
    plan.executionMs !== null && `Execution time: ${formatDurationNs(plan.executionMs * 1e6)}`,
  ].filter(Boolean).join(" · ");
  return (
    <>
      {plan.warnings.map((warning) => (
        <Alert key={warning} type="warning" showIcon style={{ marginBottom: 16 }} message={warning} />
      ))}
      <Card title="Automatic diagnosis" style={{ marginBottom: 16 }} extra={<Text type="secondary">{findingsSummary(report)}</Text>}>
        <Text type="secondary">
          The plan rules of the query pages. Rules that need the counters of a real query do not run here.
        </Text>
        <DiagnosisFindings report={report} />
      </Card>
      <Card title="Plan nodes" style={{ marginBottom: 16 }} extra={<Text type="secondary">{facts}</Text>}>
        <Paragraph type="secondary">
          {plan.analyzed
            ? "Estimated rows are for one segment and one loop; actual rows are those of the busiest segment, per loop."
            : "Estimated rows are for one segment. Use EXPLAIN ANALYZE to compare them with the actual rows; it runs the statement."}
        </Paragraph>
        <PlanNodesTable plan={plan} />
      </Card>
      <Card title="Plan text">
        <PlanText text={plan.text} style={getCodeBlockStyle(mode)} />
      </Card>
    </>
  );
}

/** Reads a pasted plan. Nothing leaves the browser. */
export default function PlanCheckerTab() {
  const [text, setText] = useState("");
  const [result, setResult] = useState<PlanParseResult | null>(null);

  const load = async (file: File) => {
    if (file.size > 4 * MAX_PLAN_LENGTH) { // UTF-8 has up to four bytes for a character
      setResult(tooLarge());
      return;
    }
    try {
      const content = await file.text();
      // The text box is slow with more than the limit.
      if (content.length <= MAX_PLAN_LENGTH) setText(content);
      setResult(parsePlan(content));
    } catch {
      setResult({ error: "The file could not be read", hint: "Choose the file again, or paste its content." });
    }
  };

  return (
    <div>
      <Card style={{ marginBottom: 16 }}>
        <Paragraph type="secondary">
          Paste the output of EXPLAIN or EXPLAIN ANALYZE, in the text or the JSON format. The plan stays in your browser: it is
          not sent to the server and not stored.
        </Paragraph>
        <Input.TextArea
          aria-label="Plan"
          className="mono"
          rows={10}
          spellCheck={false}
          placeholder={"Gather Motion 3:1  (slice1; segments: 3)  (cost=0.00..431.00 rows=1 width=8)\n  ->  Seq Scan on orders  (cost=0.00..431.00 rows=1 width=8)"}
          value={text}
          onChange={(event) => setText(event.target.value)}
        />
        <Space style={{ marginTop: 12 }}>
          <Button type="primary" icon={<PlayCircleOutlined />} onClick={() => setResult(parsePlan(text))}>
            Check plan
          </Button>
          <Upload
            accept=".txt,.json,.log,.sql,.out,.plan"
            showUploadList={false}
            beforeUpload={(file) => {
              void load(file);
              return false;
            }}
          >
            <Button icon={<UploadOutlined />}>Open file</Button>
          </Upload>
          <Button disabled={!text && !result} onClick={() => { setText(""); setResult(null); }}>
            Clear
          </Button>
        </Space>
      </Card>
      {result && ("plan" in result
        ? <PlanReport plan={result.plan} />
        : <Alert type="error" showIcon message={result.error} description={result.hint} />)}
    </div>
  );
}
