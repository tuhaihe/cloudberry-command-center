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

export interface LogErrorSample {
  time: string;
  message: string;
  hint?: string;
  user?: string;
  database?: string;
  remoteHost?: string;
  pid: number;
  sliceId: number;
  detail?: string;
  context?: string;
  statement?: string;
}

export interface LogErrorGroup {
  id: string;
  host: string;
  segindex: number;
  dbid: number;
  /** 0 when the records are not part of a query. */
  ssid: number;
  ccnt: number;
  severity: string;
  sqlstate: string;
  count: number;
  firstTime: string;
  lastTime: string;
  samples: LogErrorSample[];
}

export interface LogErrorSource {
  segindex: number;
  dbid: number;
  dataDir: string;
  logFile: string;
  error?: string;
  backlogBytes: number;
  skippedBytes: number;
  malformedRecords: number;
}

export interface LogErrorHost {
  host: string;
  state: "ok" | "problem" | "disabled" | "unsupported" | "unreachable";
  message?: string;
  pulledAt?: string;
  droppedGroups: number;
  sources: LogErrorSource[];
}

export interface LogErrorsLongRange {
  /** Whether errors that have left the memory can be read. */
  available: boolean;
  reason?: string;
  memorySeconds: number;
}

export interface LogErrorsResponse {
  generatedAt: string;
  enabled: boolean;
  /** Where the groups come from. The hosts are always the current ones. */
  source: "memory" | "archive";
  longRange: LogErrorsLongRange;
  counts: Record<string, number>;
  totalGroups: number;
  groups: LogErrorGroup[];
  droppedGroups: number;
  hosts: LogErrorHost[];
}

export interface LogErrorsQuery {
  host?: string;
  segment?: string;
  severity?: string;
  sqlstate?: string;
  scope?: string;
  ssid?: number;
  ccnt?: number;
  from?: string;
  to?: string;
  sort?: string;
  page?: number;
  page_size?: number;
}

export function getLogErrors(query: LogErrorsQuery, options: RequestOptions = {}) {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) {
    if (value !== undefined && value !== "") params.set(name, String(value));
  }
  return get<LogErrorsResponse>(`/api/errors?${params.toString()}`, options);
}
