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

import { Input, Select, Space } from "antd";
import { positiveParam, useUrlParams } from "../hooks/useUrlParams";

/** Database, name and number of days. All of them are kept in the URL. */
export default function TableListFilters({
  databases,
  days,
  dayOptions,
  dayLabel,
}: {
  databases: string[];
  days: number;
  dayOptions: number[];
  dayLabel: (days: number) => string;
}) {
  const [params, change] = useUrlParams();
  const database = params.get("database") ?? "";
  const names = database && !databases.includes(database) ? [...databases, database] : databases;
  const search = params.get("search") ?? "";
  return (
    <Space wrap>
      <Select
        aria-label="Number of days"
        value={days}
        onChange={(value) => change({ days: String(value), page: "" })}
        options={[...new Set([...dayOptions, days])]
          .sort((a, b) => a - b)
          .map((value) => ({ value, label: dayLabel(value) }))}
        style={{ minWidth: 190 }}
      />
      <Select
        aria-label="Database"
        value={database}
        onChange={(value) => change({ database: value, page: "" })}
        options={[{ value: "", label: "All databases" }, ...names.map((name) => ({ value: name, label: name }))]}
        style={{ minWidth: 160 }}
        popupMatchSelectWidth={false}
      />
      <Input.Search
        key={search}
        allowClear
        aria-label="Search by schema or table"
        placeholder="Search by schema or table"
        defaultValue={search}
        onSearch={(value) => change({ search: value.trim(), page: "" })}
        style={{ width: 260 }}
      />
    </Space>
  );
}

/** The filters that the tables of the Storage page share. */
export function useTableListFilters(defaultDays: number) {
  const [params, change] = useUrlParams();
  return {
    filters: {
      database: params.get("database") ?? "",
      search: params.get("search") ?? "",
      days: Math.min(positiveParam(params, "days", defaultDays), 400),
      page: positiveParam(params, "page", 1),
      pageSize: Math.min(positiveParam(params, "pageSize", 20), 100),
    },
    params,
    change,
  };
}
