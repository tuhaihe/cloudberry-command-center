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

import { Button, Card, Empty, Input, Radio, Select, Space, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useSearchParams } from "react-router-dom";
import { getLogErrors } from "../api/errors";
import ErrorAlert from "../components/ErrorAlert";
import { LogErrorsStatus, LogErrorsTable } from "../components/LogErrors";
import TimeRangeSelector from "../components/TimeRangeSelector";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { useApi } from "../hooks/useApi";
import { changeUrl, LOG_ERROR_FILTERS, logErrorsQueryFromUrl, logErrorsSourceLabel, segmentName } from "../logErrors";

const { Text, Title } = Typography;

const SEVERITIES = ["PANIC", "FATAL", "ERROR", "WARNING"];

export default function ErrorsPage() {
  const { range, selection } = useTimeRange();
  const [params, setParams] = useSearchParams();
  const query = logErrorsQueryFromUrl(params);
  const change = (part: Record<string, string | undefined>) =>
    setParams((old) => changeUrl(old, part), { replace: true });

  // A preset ends now, but the clocks of the hosts can be ahead. The range moves
  // with the live updates, which loads the page again.
  const from = range.from;
  const to = selection.preset === "custom" ? range.to : undefined;
  const { data, loading, refreshing, error, refresh } = useApi(
    (signal) => getLogErrors({ ...query, from, to }, { signal }),
    [JSON.stringify(query), from, to],
  );

  const filtered = LOG_ERROR_FILTERS.some((name) => query[name]);
  const clearButton = (
    <Button onClick={() => change(Object.fromEntries(LOG_ERROR_FILTERS.map((name) => [name, undefined])))}>
      Clear filters
    </Button>
  );
  const segments = [...new Set(data?.hosts.flatMap((host) => host.sources.map((source) => source.segindex)))];

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Errors
        </Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>
          Refresh
        </Button>
        {data?.enabled !== false && (
          <Radio.Group
            aria-label="Severity"
            value={query.severity ?? ""}
            onChange={(event) => change({ severity: event.target.value })}
          >
            <Radio.Button value="">All severities</Radio.Button>
            {SEVERITIES.map((severity) => (
              <Radio.Button key={severity} value={severity}>
                {severity} <strong>{data ? (data.counts[severity] ?? 0) : "–"}</strong>
              </Radio.Button>
            ))}
          </Radio.Group>
        )}
      </Space>
      {data?.enabled !== false && (
        <Space wrap style={{ display: "flex", marginBottom: 16 }}>
          <TimeRangeSelector longRange={data?.longRange ?? null} />
          {data && <Text type="secondary">{logErrorsSourceLabel(data.source)}</Text>}
        </Space>
      )}
      <ErrorAlert error={error} />
      <LogErrorsStatus data={data} />
      {data?.enabled !== false && (
        <Card loading={loading}>
          <Space wrap style={{ marginBottom: 12 }}>
            <Select
              allowClear
              showSearch
              aria-label="Host"
              placeholder="All hosts"
              style={{ width: 200 }}
              value={query.host}
              onChange={(host?: string) => change({ host })}
              options={data?.hosts.map(({ host }) => ({ value: host, label: host }))}
            />
            <Select
              allowClear
              showSearch
              aria-label="Segment"
              placeholder="All segments"
              style={{ width: 160 }}
              optionFilterProp="label"
              value={query.segment}
              onChange={(segment?: string) => change({ segment })}
              options={segments
                .sort((a, b) => a - b)
                .map((segindex) => ({ value: String(segindex), label: segmentName(segindex) }))}
            />
            <Select
              allowClear
              aria-label="Source"
              placeholder="Queries and server"
              style={{ width: 190 }}
              value={query.scope}
              onChange={(scope?: string) => change({ scope })}
              options={[
                { value: "query", label: "Queries" },
                { value: "server", label: "Server events" },
              ]}
            />
            <Input.Search
              key={query.sqlstate}
              allowClear
              aria-label="SQLSTATE"
              placeholder="SQLSTATE, e.g. 22012 or 22"
              maxLength={5}
              style={{ width: 250 }}
              defaultValue={query.sqlstate}
              onSearch={(sqlstate) => change({ sqlstate: sqlstate.trim() })}
            />
            {filtered && clearButton}
          </Space>
          {data && (
            <LogErrorsTable
              data={data}
              query={query}
              onChange={({ page, page_size, sort }) =>
                change(
                  page_size
                    ? { page: String(page), pageSize: String(page_size) }
                    : { sort },
                )
              }
              showQuery
              empty={
                <Empty
                  description={
                    filtered
                      ? "No errors match these filters in this time range"
                      : "No errors or warnings in this time range"
                  }
                />
              }
            />
          )}
        </Card>
      )}
    </div>
  );
}
