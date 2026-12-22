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

import { Empty, Spin } from "antd";
import ErrorAlert from "./ErrorAlert";
import { TrendGrid, trendSourceLabel, useTrend } from "./MetricTrendCharts";

/** Trends of the segment hosts together; the query and session counts cover the whole cluster. */
export default function SegmentHostTrends() {
  const { data, loading, error } = useTrend({ scope: "segments" });
  return (
    <section className="dashboard-trends-panel" aria-label="Segment host trends">
      <div className="dashboard-trends-head">
        <div>
          <div className="dashboard-trends-title">Segment host trends</div>
          <div className="dashboard-trends-scope">
            Segment hosts only: CPU and load are averages, memory is the share of the total, I/O, network and spill are
            sums · Queries and sessions cover the whole cluster
          </div>
        </div>
        <span className="dashboard-trends-window">{data ? trendSourceLabel(data.response) : ""}</span>
      </div>
      <ErrorAlert error={error} />
      <Spin spinning={loading && !data}>
        {data && data.response.frames.length > 0 ? (
          <TrendGrid response={data.response} requested={data.requested} />
        ) : (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="No samples for segment hosts in this time range yet"
            style={{ margin: "18px 0" }}
          />
        )}
      </Spin>
    </section>
  );
}
