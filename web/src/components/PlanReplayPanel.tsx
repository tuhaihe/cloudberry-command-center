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

import { useEffect, useMemo, useState } from "react";
import { Alert, Button, Card, Col, Empty, Row, Slider, Space, Spin, Statistic, Table, Tag, Typography } from "antd";
import {
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  StepBackwardOutlined,
  StepForwardOutlined,
} from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getQueryRuntimeReplay, type RuntimeMetricsCell } from "../api/client";
import { isNotFound } from "../api/http";
import ErrorAlert from "./ErrorAlert";
import { formatBytes } from "../format";

const { Text } = Typography;

function formatTime(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function cellKey(cell: RuntimeMetricsCell): string {
  return `${cell.sliceId}:${cell.segindex}`;
}

function cellCPU(cell: RuntimeMetricsCell): number {
  return (cell.runtimeMetrics?.utime ?? 0) + (cell.runtimeMetrics?.stime ?? 0);
}

export default function PlanReplayPanel({
  ssid,
  ccnt,
  completed = false,
}: {
  ssid: number;
  ccnt: number;
  completed?: boolean;
}) {
  const { data: loaded, loading, refreshing, error, refresh } = useApi(
    (signal) => getQueryRuntimeReplay(ssid, ccnt, undefined, { signal }),
    [ssid, ccnt],
    completed ? 0 : 5000,
  );
  // 404: an ended session, for a user who sees only their own work. The hook
  // keeps the last data, which must not stay on the page.
  const notFound = isNotFound(error);
  const data = notFound ? null : loaded;
  const frames = data?.frames ?? [];
  const [selectedTime, setSelectedTime] = useState<string | null>(null);
  const [playing, setPlaying] = useState(false);

  useEffect(() => {
    setSelectedTime(null);
    setPlaying(false);
  }, [ssid, ccnt]);

  const selectedIndex = useMemo(() => {
    if (frames.length === 0) return 0;
    if (selectedTime) {
      const index = frames.findIndex((frame) => frame.time === selectedTime);
      if (index >= 0) return index;
    }
    return frames.length - 1;
  }, [frames, selectedTime]);
  const selectedFrame = frames[selectedIndex];

  // The replay response carries cells for the newest frame only. Cells of
  // another frame are fetched when it is selected. Older frames outside the
  // server's detail window keep totals only (detailed === false).
  const selectedFrameTime = selectedFrame?.time;
  const needsCells = !!selectedFrame && selectedFrame.hasCells === false && selectedFrame.detailed !== false;
  const [fetchedCells, setFetchedCells] = useState<{ time: string; cells: RuntimeMetricsCell[] } | null>(null);
  const [cellsLoading, setCellsLoading] = useState(false);
  useEffect(() => {
    if (!needsCells || !selectedFrameTime) return;
    let cancelled = false;
    setCellsLoading(true);
    getQueryRuntimeReplay(ssid, ccnt, selectedFrameTime)
      .then((response) => {
        if (cancelled) return;
        const match = response.frames.find((frame) => frame.time === selectedFrameTime);
        setFetchedCells({ time: selectedFrameTime, cells: match?.cells ?? [] });
      })
      .catch(() => {
        if (!cancelled) setFetchedCells({ time: selectedFrameTime, cells: [] });
      })
      .finally(() => {
        if (!cancelled) setCellsLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [needsCells, selectedFrameTime, ssid, ccnt]);
  const selectedCells: RuntimeMetricsCell[] = !selectedFrame
    ? []
    : selectedFrame.hasCells === false
      ? fetchedCells?.time === selectedFrame.time
        ? fetchedCells.cells
        : []
      : selectedFrame.cells;
  const totalsOnly = selectedFrame?.detailed === false;

  useEffect(() => {
    if (!playing || frames.length < 2) return;
    if (selectedIndex >= frames.length - 1) {
      setPlaying(false);
      return;
    }
    const timer = window.setTimeout(() => {
      const next = frames[selectedIndex + 1];
      if (next) setSelectedTime(next.time);
    }, 700);
    return () => window.clearTimeout(timer);
  }, [frames, playing, selectedIndex]);

  const goTo = (index: number) => {
    const frame = frames[index];
    if (!frame) return;
    setPlaying(false);
    setSelectedTime(frame.time);
  };

  const togglePlayback = () => {
    if (playing) {
      setPlaying(false);
      return;
    }
    if (frames.length < 2) return;
    if (selectedIndex >= frames.length - 1 && frames[0]) {
      setSelectedTime(frames[0].time);
    }
    setPlaying(true);
  };

  const firstFrame = frames[0];
  const lastFrame = frames[frames.length - 1];
  const coverageSeconds =
    frames.length > 1 && firstFrame && lastFrame
      ? (new Date(lastFrame.time).getTime() - new Date(firstFrame.time).getTime()) / 1000
      : 0;
  const frameSpan =
    coverageSeconds > 0
      ? coverageSeconds >= 60
        ? `${Math.round(coverageSeconds / 60)} min coverage`
        : `${coverageSeconds.toFixed(0)}s coverage`
      : "single snapshot";

  return (
    <Card
      title="Plan replay"
      style={{ marginBottom: 16 }}
      extra={
        <Space>
          {data?.available && (
            <Text type="secondary">
              {frames.length} snapshots · {frameSpan}
            </Text>
          )}
          <Button size="small" icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
            Refresh
          </Button>
        </Space>
      }
    >
      <ErrorAlert error={notFound ? null : error} />
      <Spin spinning={loading}>
        {!data && !loading && (!error || notFound) && <Empty description="No replay data available" />}
        {data && frames.length === 0 && (
          <Empty
            description={
              data.message ||
              "No retained procfs snapshots were found for this query. Replay covers the in-memory procfs window only."
            }
          />
        )}
        {data && frames.length > 0 && selectedFrame && (
          <>
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: 12 }}
              message="Slice-level replay from procfs snapshots"
              description="Each frame is a sampled slice × segment snapshot. The timeline is in-memory (about 30 minutes at the default refresh interval); rows are not part of procfs metrics."
            />
            <div style={{ marginBottom: 12 }}>
              <Space wrap align="center" size={[8, 8]}>
                <Button
                  type="primary"
                  shape="circle"
                  aria-label={playing ? "Pause plan replay" : "Play plan replay"}
                  icon={playing ? <PauseCircleOutlined /> : <PlayCircleOutlined />}
                  onClick={togglePlayback}
                  disabled={frames.length < 2}
                />
                <Button
                  aria-label="Previous replay frame"
                  icon={<StepBackwardOutlined />}
                  onClick={() => goTo(selectedIndex - 1)}
                  disabled={selectedIndex === 0}
                />
                <Button
                  aria-label="Next replay frame"
                  icon={<StepForwardOutlined />}
                  onClick={() => goTo(selectedIndex + 1)}
                  disabled={selectedIndex >= frames.length - 1}
                />
                <Tag color="blue">Frame {selectedIndex + 1} / {frames.length}</Tag>
                <Text strong className="mono">{formatTime(selectedFrame.time)}</Text>
                {selectedFrame.dataQuality?.isPartial && <Tag color="orange">partial sample</Tag>}
              </Space>
              <Slider
                min={0}
                max={Math.max(0, frames.length - 1)}
                value={selectedIndex}
                onChange={goTo}
                disabled={frames.length < 2}
                tooltip={{ formatter: (value) => formatTime(frames[value ?? 0]?.time) }}
                style={{ marginTop: 8, marginBottom: 4 }}
              />
              <div style={{ display: "flex", justifyContent: "space-between" }}>
                <Text type="secondary" style={{ fontSize: 12 }}>{formatTime(firstFrame?.time)}</Text>
                <Text type="secondary" style={{ fontSize: 12 }}>{formatTime(lastFrame?.time)}</Text>
              </div>
            </div>

            <Row gutter={[12, 12]} style={{ marginBottom: 16 }}>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="CPU ticks" value={selectedFrame.total.cpuTicks} />
              </Col>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="RSS" value={formatBytes(selectedFrame.total.rssBytes)} />
              </Col>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="Spill" value={formatBytes(selectedFrame.total.spillBytes)} />
              </Col>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="Disk read" value={formatBytes(selectedFrame.total.readBytes)} />
              </Col>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="Disk write" value={formatBytes(selectedFrame.total.writeBytes)} />
              </Col>
              <Col xs={12} sm={8} md={4}>
                <Statistic title="Slice cells" value={selectedFrame.total.cellCount} />
              </Col>
            </Row>

            {totalsOnly && (
              <Alert
                type="warning"
                showIcon
                style={{ marginBottom: 12 }}
                message="Only totals are kept for this frame"
                description="Per-slice cells are kept for the most recent snapshots only. Older frames keep the query totals shown above."
              />
            )}
            <Table
              size="small"
              pagination={false}
              loading={needsCells && cellsLoading}
              dataSource={selectedCells}
              rowKey={cellKey}
              scroll={{ x: 1000 }}
              columns={[
                {
                  title: "Slice",
                  dataIndex: "sliceId",
                  key: "sliceId",
                  fixed: "left" as const,
                  width: 100,
                  render: (value: number) => (value === 0 ? "0 (coord.)" : value),
                },
                {
                  title: "Segment",
                  dataIndex: "segindex",
                  key: "segindex",
                  width: 100,
                  render: (value: number) => (value < 0 ? "coord." : value),
                },
                {
                  title: "State",
                  key: "state",
                  width: 110,
                  render: (_: unknown, cell: RuntimeMetricsCell) => cell.runtimeMetrics?.state || "—",
                },
                {
                  title: "CPU ticks",
                  key: "cpu",
                  width: 110,
                  render: (_: unknown, cell: RuntimeMetricsCell) => <span className="mono">{cellCPU(cell)}</span>,
                },
                {
                  title: "RSS",
                  key: "rss",
                  width: 110,
                  render: (_: unknown, cell: RuntimeMetricsCell) => formatBytes(cell.runtimeMetrics?.vmRss),
                },
                {
                  title: "Peak memory",
                  key: "peak",
                  width: 120,
                  render: (_: unknown, cell: RuntimeMetricsCell) => formatBytes(cell.runtimeMetrics?.vmPeak),
                },
                {
                  title: "Spill",
                  key: "spill",
                  width: 150,
                  render: (_: unknown, cell: RuntimeMetricsCell) =>
                    `${formatBytes(cell.runtimeMetrics?.procSpill?.size)} · ${cell.runtimeMetrics?.procSpill?.files ?? 0} files`,
                },
                {
                  title: "Read",
                  key: "read",
                  width: 110,
                  render: (_: unknown, cell: RuntimeMetricsCell) => formatBytes(cell.runtimeMetrics?.procIo?.readBytes),
                },
                {
                  title: "Write",
                  key: "write",
                  width: 110,
                  render: (_: unknown, cell: RuntimeMetricsCell) => formatBytes(cell.runtimeMetrics?.procIo?.writeBytes),
                },
              ]}
            />
          </>
        )}
      </Spin>
    </Card>
  );
}
