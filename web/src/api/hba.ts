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

import { get, post, type RequestOptions } from "./http";

const BASE = "/api/configuration/hba";

export interface HbaRule {
  line: number;
  type: string;
  databases: string[];
  users: string[];
  address?: string;
  method: string;
  options?: string[];
  comment?: string;
  error?: string;
  warning?: string;
}

export interface HbaLine {
  line: number;
  text: string;
}

export interface HbaFile {
  path: string;
  hash: string;
  content: string;
  rules: HbaRule[];
  errors: HbaLine[];
  modifiedAt: string;
  loadedAt: string;
  notLoaded: boolean;
  editable: boolean;
  interrupted: boolean;
}

export interface HbaCheck {
  diff: string;
  errors: HbaLine[];
  blocked: string[];
  warnings: HbaLine[];
}

export interface HbaConnection {
  user: string;
  database: string;
  /** Empty for the Unix socket. */
  address: string;
  ssl: boolean;
}

export interface HbaMatch {
  rule: HbaRule | null;
  knownUser: boolean;
}

export interface HbaStandby {
  configured: boolean;
  host?: string;
  path?: string;
  dataDir?: string;
  sameRules: boolean;
  diff?: string;
  error?: string;
}

export interface HbaVersion {
  id: string;
  replacedAt: string;
  replacedBy: string;
}

export const getHba = (options: RequestOptions = {}) => get<HbaFile>(BASE, options);

export const getHbaStandby = (options: RequestOptions = {}) => get<HbaStandby>(`${BASE}/standby`, options);

export const getHbaVersions = (options: RequestOptions = {}) =>
  get<{ versions: HbaVersion[] }>(`${BASE}/versions`, options);

export const getHbaVersion = (id: string) =>
  get<{ content: string }>(`${BASE}/version?id=${encodeURIComponent(id)}`);

/** Finds the rule for a connection, in content when it is given. */
export const matchHba = (connection: HbaConnection, content?: string) =>
  post<HbaMatch>(`${BASE}/match`, { ...connection, content });

export const previewHba = (hash: string, content: string) => post<HbaCheck>(`${BASE}/preview`, { hash, content });

export const saveHba = (hash: string, content: string) => post<{ saved: boolean }>(`${BASE}/save`, { hash, content });
