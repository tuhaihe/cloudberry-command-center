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

// ---------------------------------------------------------------------------
// Command Center settings (read-only)
// ---------------------------------------------------------------------------

export interface SettingsBuildInfo {
  version: string;
  revision?: string;
  buildTime?: string;
  goVersion: string;
  vcsModified: boolean;
}

export interface SettingsInstanceInfo {
  clusterId: string;
  role: string;
  uptimeSeconds: number;
  uiPort: number;
  grpcPort: number;
  csvPort: number;
  grpcListenAddress: string;
  csvListenAddress: string;
  uiListenAddress: string;
  build: SettingsBuildInfo;
}

export interface SettingsSecurityInfo {
  authEnabled: boolean;
  signInMethods: string[];
  sessionTtlSeconds: number;
  adminRoles: string[];
  operatorRoles: string[];
  defaultRole: string;
  basicRoles: string[];
  auditLogLimit: number;
  uiTlsEnabled: boolean;
  grpcTlsEnabled: boolean;
  grpcClientCertRequired: boolean;
  csvTlsEnabled: boolean;
}

export interface SettingsMonitoringInfo {
  procfsEnabled: boolean;
  planNodeProgressEnabled: boolean;
  procfsRefreshSeconds: number;
  procfsRetentionSeconds: number;
  sessionRefreshSeconds: number;
  queriesRefreshSeconds: number;
  alertsEnabled: boolean;
  alertEvaluationSeconds: number;
  alertHistoryLimit: number;
  alertRuleCount: number;
  enabledAlertRuleCount: number;
  probesEnabled: boolean;
  probeIntervalSeconds: number;
  probeCustomSql: boolean;
  workloadRulesEnabled: boolean;
  workloadRuleEvaluationSeconds: number;
  workloadRuleHistoryLimit: number;
  workloadRuleCount: number;
  workloadRuleEnabledCount: number;
  workloadRuleDryRunCount: number;
  workloadRuleEnforceCount: number;
}

export interface SettingsSQLEditorInfo {
  enabled: boolean;
  maxRows: number;
  statementTimeoutSeconds: number;
  historyLimit: number;
  allowedRoles: string[];
  writeRoles: string[];
}

export interface SettingsResponse {
  generatedAt: string;
  readOnly: boolean;
  instance: SettingsInstanceInfo;
  security: SettingsSecurityInfo;
  monitoring: SettingsMonitoringInfo;
  sqlEditor: SettingsSQLEditorInfo;
}

export function getSettings(options: RequestOptions = {}) {
  return get<SettingsResponse>("/api/settings", options);
}
