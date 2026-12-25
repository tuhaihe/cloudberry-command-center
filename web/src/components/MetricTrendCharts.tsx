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
import { Card, Empty, Select, Space, Spin, Tooltip, Typography } from "antd";
import { useApi } from "../hooks/useApi";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { getMetricsTrend, type TrendParams, type TrendResponse } from "../api/client";
import ErrorAlert from "./ErrorAlert";
import { formatBytes, formatPercent } from "../format";
import { memoryChartTitle } from "../hostMemory";
import {
  latestValue,
  lineRuns,
  maxGapMs,
  memorySeries,
  metricSeries,
  ratioSeries,
  selectPoints,
  trendAxis,
  trendRequestWindow,
  type TimeWindow,
  type TrendSeries,
} from "../trends";

const { Text } = Typography;

const SERIES_COLORS = ["#4dd0e1", "#ffb74d", "#81c784", "#b39ddb"];

type ScaleMode = "percent" | "number" | "bytes" | "rate";

function niceCeiling(value: number, minimum = 1): number {
  if (!Number.isFinite(value) || value <= 0) return minimum;
  const exponent = Math.floor(Math.log10(value));
  const fraction = value / 10 ** exponent;
  const nice = fraction <= 1 ? 1 : fraction <= 2 ? 2 : fraction <= 5 ? 5 : 10;
  return Math.max(nice * 10 ** exponent, minimum);
}

function compactBytes(value: number): string {
  if (value >= 1073741824) return `${Number((value / 1073741824).toFixed(1))}GB`;
  if (value >= 1048576) return `${Number((value / 1048576).toFixed(1))}MB`;
  if (value >= 1024) return `${Number((value / 1024).toFixed(1))}KB`;
  return `${Math.round(value)}B`;
}

function scaleMaximum(values: number[], mode: ScaleMode): number {
  const rawMax = values.reduce((max, value) => Math.max(max, value), 0);
  if (mode === "percent") return Math.max(100, rawMax);
  const minimum = mode === "number" ? 2 : 1024;
  return niceCeiling(rawMax * 1.15, minimum);
}

function formatScale(value: number, mode: ScaleMode): string {
  if (mode === "percent") return `${Math.round(value)}%`;
  if (mode === "number") return Number(value.toFixed(1)).toLocaleString();
  return mode === "rate" ? `${compactBytes(value)}/s` : compactBytes(value);
}

function formatLatest(value: number | null, mode: ScaleMode): string {
  if (value === null) return "—";
  if (mode === "percent") return formatPercent(value);
  if (mode === "number") return Number(value.toFixed(2)).toLocaleString();
  return mode === "rate" ? `${formatBytes(value)}/s` : formatBytes(value);
}

// The date goes on its own line, so that three labels fit under a narrow chart.
function axisTime(time: number, axis: TimeWindow): string {
  const date = new Date(time);
  const clock = date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  if (axis.to - axis.from < 24 * 60 * 60 * 1000) return clock;
  return `${date.toLocaleDateString([], { month: "short", day: "numeric" })}\n${clock}`;
}

function stepLabel(seconds: number): string {
  if (seconds >= 3600) return `${seconds / 3600} h`;
  if (seconds >= 60) return `${seconds / 60} min`;
  return `${seconds} s`;
}

export interface ChartDefinition {
  title: string;
  hint?: string;
  mode: ScaleMode;
  series: TrendSeries[];
}

export function MetricLineChart({
  chart,
  times,
  axis,
  gapMs,
}: {
  chart: ChartDefinition;
  times: number[];
  axis: TimeWindow;
  gapMs: number;
}) {
  const { title, hint, mode, series } = chart;
  const values = series
    .flatMap((item) => [...item.values, ...item.peaks])
    .filter((value): value is number => value !== null);
  const scaleMax = scaleMaximum(values, mode);
  const width = 600;
  const height = 120;
  const padY = 6;
  const padX = 3;
  const plotHeight = height - padY * 2;
  const xFor = (time: number) =>
    padX + ((time - axis.from) / Math.max(1, axis.to - axis.from)) * (width - padX * 2);
  const yFor = (value: number) =>
    height - padY - (Math.min(Math.max(value, 0), scaleMax) / scaleMax) * plotHeight;

  const lines = (key: string, points: Array<number | null>, color: string, peak: boolean) =>
    lineRuns(times, points, gapMs).map((run) => {
      const first = run[0];
      const last = run[run.length - 1];
      if (!first || !last) return null;
      // A single sample between two gaps is drawn as a short line.
      const coordinates = run.length > 1
        ? run.map((point) => `${xFor(point.time).toFixed(1)},${yFor(point.value).toFixed(1)}`).join(" ")
        : `${(xFor(first.time) - 1).toFixed(1)},${yFor(first.value).toFixed(1)} ${(xFor(last.time) + 1).toFixed(1)},${yFor(last.value).toFixed(1)}`;
      return (
        <polyline
          key={`${key}-${first.time}`}
          points={coordinates}
          fill="none"
          stroke={color}
          strokeWidth={peak ? 1 : 2}
          strokeDasharray={peak ? "3 3" : undefined}
          strokeOpacity={peak ? 0.7 : 1}
          vectorEffect="non-scaling-stroke"
          strokeLinejoin="round"
          strokeLinecap="round"
        />
      );
    });

  return (
    <Card size="small" style={{ height: "100%" }}>
      <div style={{ display: "flex", flexWrap: "wrap", justifyContent: "space-between", columnGap: 8, marginBottom: 4 }}>
        <Tooltip title={hint}>
          <Text strong style={{ whiteSpace: "nowrap" }}>{title}</Text>
        </Tooltip>
        <Space wrap size={[8, 0]} style={{ justifyContent: "flex-end" }}>
          {series.map((item, index) => (
            <Text key={item.name} style={{ fontSize: 12, color: "inherit" }}>
              <span
                style={{
                  display: "inline-block",
                  width: 8,
                  height: 8,
                  borderRadius: 4,
                  background: SERIES_COLORS[index],
                  marginRight: 4,
                }}
              />
              {item.name}: {formatLatest(latestValue(item.values), mode)}
            </Text>
          ))}
        </Space>
      </div>
      {values.length === 0 ? (
        <div style={{ height, display: "flex", alignItems: "center", justifyContent: "center" }}>
          <Text type="secondary">Not reported in this time range</Text>
        </div>
      ) : (
        <div style={{ display: "flex", gap: 4 }}>
          {/* HTML labels, because the SVG is stretched to the card width. */}
          <div aria-hidden="true" className="metric-trend-yaxis" style={{ height }}>
            {[1, 0.5, 0].map((fraction) => (
              <span key={fraction}>{formatScale(scaleMax * fraction, mode)}</span>
            ))}
          </div>
          <svg
            viewBox={`0 0 ${width} ${height}`}
            style={{ flex: 1, minWidth: 0 }}
            height={height}
            role="img"
            aria-label={`${title} trend, Y axis 0 to ${formatScale(scaleMax, mode)}`}
            preserveAspectRatio="none"
          >
            {[0, 0.5, 1].map((fraction) => {
              const y = padY + plotHeight * fraction;
              return (
                <line
                  key={fraction}
                  x1={padX}
                  x2={width - padX}
                  y1={y}
                  y2={y}
                  stroke="var(--cc-border)"
                  strokeWidth={1}
                  strokeDasharray={fraction === 0.5 ? "2 3" : undefined}
                  strokeOpacity={0.8}
                  vectorEffect="non-scaling-stroke"
                />
              );
            })}
            {series.map((item, index) => {
              const color = SERIES_COLORS[index] ?? "currentColor";
              return (
                <g key={item.name}>
                  {lines("peak", item.peaks, color, true)}
                  {lines("value", item.values, color, false)}
                </g>
              );
            })}
          </svg>
        </div>
      )}
      <div style={{ display: "flex", justifyContent: "space-between", marginTop: 2, paddingLeft: 60, whiteSpace: "pre", lineHeight: 1.3 }}>
        <Text type="secondary" style={{ fontSize: 11 }}>{axisTime(axis.from, axis)}</Text>
        <Text type="secondary" style={{ fontSize: 11, textAlign: "center" }}>{axisTime((axis.from + axis.to) / 2, axis)}</Text>
        <Text type="secondary" style={{ fontSize: 11, textAlign: "right" }}>{axisTime(axis.to, axis)}</Text>
      </div>
    </Card>
  );
}

/** The charts of the cluster, or of one host when hostName is set. */
export function trendCharts(response: TrendResponse, hostName?: string): ChartDefinition[] {
  const points = selectPoints(response.frames, hostName);
  const memory = memorySeries(points);
  const queries: ChartDefinition = hostName === undefined
    ? {
        title: "Queries",
        mode: "number",
        series: [
          metricSeries(points, "running", "runningQueries"),
          metricSeries(points, "queued", "queuedQueries"),
          metricSeries(points, "blocked", "blockedQueries"),
        ],
      }
    : { title: "Active queries", mode: "number", series: [metricSeries(points, "queries", "activeQueries")] };
  return [
    {
      title: "CPU usage",
      mode: "percent",
      series: [
        metricSeries(points, "total", "cpuUsage", 100),
        metricSeries(points, "user", "cpuUser", 100),
        metricSeries(points, "system", "cpuSystem", 100),
      ],
    },
    {
      title: "CPU I/O wait and steal",
      mode: "percent",
      series: [
        metricSeries(points, "I/O wait", "cpuIowait", 100),
        metricSeries(points, "steal", "cpuSteal", 100),
      ],
    },
    {
      title: "Load average",
      mode: "number",
      series: [metricSeries(points, "1 min", "load1"), metricSeries(points, "5 min", "load5")],
    },
    { title: memoryChartTitle(memory.source), mode: "percent", series: [memory.series] },
    {
      title: "Swap and committed memory",
      hint: "Swap used of the swap total, and memory committed of the kernel's commit limit",
      mode: "percent",
      series: [
        ratioSeries(points, "swap", "swapUsedBytes", "swapTotalBytes"),
        ratioSeries(points, "committed", "committedBytes", "commitLimitBytes"),
      ],
    },
    queries,
    ...(hostName === undefined
      ? [{
          title: "Sessions",
          mode: "number" as const,
          series: [
            metricSeries(points, "sessions", "sessions"),
            metricSeries(points, "max_connections", "maxConnections"),
          ],
        }]
      : []),
    {
      title: "Host I/O",
      hint: "Everything that the disks of the host read and write, including other programs",
      mode: "rate",
      series: [
        metricSeries(points, "read", "hostReadBytesPerSec"),
        metricSeries(points, "write", "hostWriteBytesPerSec"),
      ],
    },
    {
      title: "Query I/O",
      hint: "Only what the database's query processes read and write",
      mode: "rate",
      series: [
        metricSeries(points, "read", "queryReadBytesPerSec"),
        metricSeries(points, "write", "queryWriteBytesPerSec"),
      ],
    },
    {
      title: "Network",
      mode: "rate",
      series: [
        metricSeries(points, "received", "netRxBytesPerSec"),
        metricSeries(points, "sent", "netTxBytesPerSec"),
      ],
    },
    { title: "Query spill", mode: "bytes", series: [metricSeries(points, "spill", "spillBytes")] },
  ];
}

export function TrendGrid({
  response,
  requested,
  hostName,
}: {
  response: TrendResponse;
  requested: { from: string; to: string };
  hostName?: string;
}) {
  const charts = useMemo(() => trendCharts(response, hostName), [response, hostName]);
  const times = response.frames.map((frame) => Date.parse(frame.time));
  const axis = trendAxis(response, requested);
  return (
    <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(280px, 1fr))", gap: 12 }}>
      {charts.map((chart) => (
        <MetricLineChart key={chart.title} chart={chart} times={times} axis={axis} gapMs={maxGapMs(response.stepSeconds)} />
      ))}
    </div>
  );
}

/** Where the points come from, for the panel header. */
export function trendSourceLabel(response: Pick<TrendResponse, "source" | "stepSeconds">): string {
  const step = response.stepSeconds > 0 ? `${stepLabel(response.stepSeconds)} steps` : "live samples";
  return response.source === "clickhouse"
    ? `${step} · solid: average, dashed: maximum`
    : `${step} · in-memory history`;
}

/**
 * Loads the trend of the global time range. Live updates move the range, which
 * changes the deps and refetches; adding a live refresh here would fetch twice.
 */
export function useTrend(params: Omit<TrendParams, "from" | "to">) {
  const { range } = useTimeRange();
  const requested = trendRequestWindow(range);
  const api = useApi(
    async (signal) => ({ response: await getMetricsTrend({ ...params, ...requested }, { signal }), requested }),
    [requested.from, requested.to, params.host, params.scope],
  );
  return api;
}

export function HostTrendsPanel({ hostNames }: { hostNames: string[] }) {
  const [picked, setPicked] = useState<string | undefined>();
  const hostName = picked && hostNames.includes(picked) ? picked : hostNames[0];
  return (
    <Card
      title="Host trends"
      style={{ marginBottom: 16 }}
      extra={
        <Select
          aria-label="Trend host"
          value={hostName}
          onChange={setPicked}
          placeholder="Select host"
          options={hostNames.map((name) => ({ label: name, value: name }))}
          style={{ width: 160 }}
          disabled={hostNames.length === 0}
        />
      }
    >
      {hostName ? <HostTrends hostName={hostName} /> : <Empty description="No hosts known yet" />}
    </Card>
  );
}

function HostTrends({ hostName }: { hostName: string }) {
  const { data, loading, error } = useTrend({ host: hostName });
  // While another host loads, the old answer has no points for this one.
  const hasData = data?.response.frames.some((frame) => frame.hosts.some((host) => host.hostName === hostName));
  return (
    <>
      <ErrorAlert error={error} />
      <Spin spinning={loading && !data}>
        {data && hasData ? (
          <>
            <div style={{ marginBottom: 8 }}>
              <Text type="secondary">{trendSourceLabel(data.response)}</Text>
            </div>
            <TrendGrid response={data.response} requested={data.requested} hostName={hostName} />
          </>
        ) : (
          <Empty description={`No samples for ${hostName} in this time range`} />
        )}
      </Spin>
    </>
  );
}
