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

import { get, type RequestOptions } from "./http";
import type {
  TableActivityResponse,
  TableGrowthResponse,
  TableHistoryResponse,
  TableUseKind,
} from "./types";

export interface TableListParams {
  database?: string;
  search?: string;
  days: number;
  page: number;
  pageSize: number;
}

export interface TableActivityParams extends TableListParams {
  use?: TableUseKind;
  sort?: string;
  order?: "asc" | "desc";
}

function queryString(params: object): string {
  const query = new URLSearchParams();
  for (const [name, value] of Object.entries(params)) {
    if (value !== undefined && value !== "") query.set(name, String(value));
  }
  return query.toString();
}

export function getTableActivity(params: TableActivityParams, options: RequestOptions = {}) {
  return get<TableActivityResponse>(`/api/tables/activity?${queryString(params)}`, options);
}

export function getTableGrowth(params: TableListParams, options: RequestOptions = {}) {
  return get<TableGrowthResponse>(`/api/tables/growth?${queryString(params)}`, options);
}

export function getTableHistory(
  params: { database: string; schema: string; table: string; days: number },
  options: RequestOptions = {},
) {
  return get<TableHistoryResponse>(`/api/tables/history?${queryString(params)}`, options);
}
