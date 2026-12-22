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

export interface AlertItem {
  id: string;
  ruleId: string;
  ruleName: string;
  severity: "critical" | "warning";
  fingerprint: string;
  title: string;
  detail: string;
  /** Shortened SQL text; only present for query alerts. */
  queryText?: string;
  target: string;
  value?: number;
  threshold?: number;
  unit?: string;
  startedAt: string;
  firedAt: string;
  lastSeenAt: string;
  resolvedAt?: string;
  acknowledgedAt?: string;
  acknowledgedBy?: string;
}

export interface AlertRuleView {
  id: string;
  name: string;
  description: string;
  severity: string;
  enabled: boolean;
  threshold: number;
  thresholdUnit: string;
  forSeconds: number;
}

export interface AlertsSummary {
  active: number;
  critical: number;
  warning: number;
  acknowledged: number;
}

export interface NotificationChannelStatus {
  name: string;
  type: "webhook" | "email";
  lastSuccessAt?: string;
  /** Sanitized by the server: never holds an address or a secret. */
  lastError?: string;
  lastErrorAt?: string;
  pending: number;
  dropped: number;
}

export interface AlertsResponse {
  generatedAt: string;
  enabled: boolean;
  evaluationIntervalSeconds: number;
  stateFile: string;
  active: AlertItem[];
  history: AlertItem[];
  rules: AlertRuleView[];
  summary: AlertsSummary;
  notifications: NotificationChannelStatus[];
}

export function getAlerts(options: RequestOptions = {}) {
  return get<AlertsResponse>("/api/alerts", options);
}

export function ackAlert(id: string, options: RequestOptions = {}) {
  return post<AlertItem>("/api/alerts/ack", { id }, options);
}

/** Send a test message to a configured channel. Rejects when delivery fails. */
export function testNotification(channel: string, options: RequestOptions = {}) {
  return post<{ ok: boolean }>("/api/alerts/test-notification", { channel }, options);
}
