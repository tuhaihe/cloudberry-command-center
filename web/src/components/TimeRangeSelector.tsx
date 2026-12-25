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

import { useEffect, useState } from "react";
import { Button, DatePicker, Modal, Select, Space, Tooltip, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { useApi } from "../hooks/useApi";
import { getMetricsTrend } from "../api/client";
import {
  formatTimeRangeWindow,
  LIVE_RANGE_MS,
  longestLivePreset,
  needsLongHistory,
  timeRangeOptions,
  type TimeRangePreset,
} from "../timeRange";

const { RangePicker } = DatePicker;
const { Text } = Typography;

function presetLabel(preset: TimeRangePreset): string {
  return timeRangeOptions.find((option) => option.value === preset)?.label ?? "Time range";
}

interface TimeRangeSelectorProps {
  /** For a page whose data has its own history; null while that is not known. */
  longRange?: { available: boolean; reason?: string; memorySeconds: number } | null;
}

export default function TimeRangeSelector({ longRange: own }: TimeRangeSelectorProps) {
  const { range, selection, setPreset, setCustomRange, refreshWindow } = useTimeRange();
  const [customOpen, setCustomOpen] = useState(false);
  const [draftRange, setDraftRange] = useState<[Dayjs, Dayjs] | null>(null);

  // An empty window: only the answer about longer ranges is needed.
  const { data } = useApi(
    (signal) =>
      own === undefined ? getMetricsTrend({ from: new Date().toISOString() }, { signal }) : Promise.resolve(null),
    [own === undefined],
  );
  const longRange = own === undefined ? data?.longRange : (own ?? undefined);
  const liveOnly = longRange !== undefined && !longRange.available;
  const memoryMs = own ? own.memorySeconds * 1000 : LIVE_RANGE_MS;
  const maxDays = own === undefined ? data?.longRange.maxDays : undefined;

  useEffect(() => {
    if (!liveOnly || !needsLongHistory(selection, Date.now(), memoryMs)) return;
    // Memory can hold less than the shortest preset, which then has to do.
    const fallback = longestLivePreset(memoryMs);
    if (selection.preset !== fallback) setPreset(fallback);
  }, [liveOnly, memoryMs, selection, setPreset]);

  const options = timeRangeOptions.map((option) => {
    if (!liveOnly || option.value === "30m") return option;
    if (option.value !== "custom" && !needsLongHistory({ preset: option.value }, Date.now(), memoryMs)) return option;
    return {
      ...option,
      disabled: true,
      title: longRange?.reason,
      label: <Tooltip title={longRange?.reason} placement="right">{option.label}</Tooltip>,
    };
  });
  const tooWide =
    draftRange !== null && maxDays !== undefined && draftRange[1].diff(draftRange[0], "day", true) > maxDays;

  const openCustom = () => {
    setDraftRange([dayjs(range.from), dayjs(range.to)]);
    setCustomOpen(true);
  };

  const applyCustom = () => {
    if (!draftRange || !draftRange[0].isBefore(draftRange[1])) {
      return;
    }
    setCustomRange(draftRange[0].toISOString(), draftRange[1].toISOString());
    setCustomOpen(false);
  };

  const handlePreset = (value: string) => {
    if (value === "custom") {
      openCustom();
      return;
    }
    setPreset(value as Exclude<TimeRangePreset, "custom">);
  };

  return (
    <Space wrap size={[8, 8]} align="center">
      <Tooltip title="Applies to the trend charts, Query History, Errors and Usage.">
        <Text type="secondary">Time range</Text>
      </Tooltip>
      <Select
        aria-label="Global time range"
        value={selection.preset}
        options={options}
        onChange={handlePreset}
        style={{ width: 190 }}
        popupMatchSelectWidth={false}
      />
      <Text type="secondary" style={{ fontSize: 12 }}>
        {formatTimeRangeWindow(range.from, range.to)}
      </Text>
      {liveOnly && <Text type="secondary" style={{ fontSize: 12 }}>Longer ranges need ClickHouse</Text>}
      <Tooltip title={`Recalculate ${presetLabel(range.preset)} window`}>
        <Button
          size="small"
          type="text"
          aria-label="Refresh time range window"
          icon={<ReloadOutlined />}
          onClick={() => refreshWindow()}
        />
      </Tooltip>

      <Modal
        title="Custom time range"
        open={customOpen}
        onOk={applyCustom}
        onCancel={() => setCustomOpen(false)}
        okText="Apply"
        okButtonProps={{
          disabled: !draftRange || !draftRange[0].isBefore(draftRange[1]),
        }}
        destroyOnHidden
      >
        <RangePicker
          showTime
          allowClear={false}
          value={draftRange}
          onChange={(values) => {
            if (values?.[0] && values?.[1]) {
              setDraftRange([values[0], values[1]]);
            }
          }}
          style={{ width: "100%", marginTop: 12 }}
        />
        {tooWide && (
          <Text type="warning">Trend charts show at most {maxDays} days.</Text>
        )}
      </Modal>
    </Space>
  );
}
