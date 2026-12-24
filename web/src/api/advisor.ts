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
import type {
  ConfigAdvisorReport,
  HostConfigAdvisorReport,
  RecommendationLimits,
  RecommendationLimitsState,
  RecommendationsResponse,
  ScanSchedule,
  ScanStatus,
} from "./types";

export function getRecommendations(options: RequestOptions = {}) {
  return get<RecommendationsResponse>("/api/recommendations", options);
}

export function runMaintenanceScan() {
  return post<ScanStatus>("/api/recommendations/run", {});
}

/** `version` is the one the user edited; the server refuses an outdated one. */
export function setScanSchedule(schedule: ScanSchedule, version: number) {
  return post<ScanStatus>("/api/recommendations/schedule", { ...schedule, version });
}

/** Change the limits; null goes back to the config file. */
export function setRecommendationLimits(version: number, limits: RecommendationLimits | null) {
  return post<RecommendationLimitsState>("/api/recommendations/limits", { version, limits });
}

export function getConfigAdvisor(options: RequestOptions = {}) {
  return get<ConfigAdvisorReport>("/api/config-advisor", options);
}

export function getHostConfigAdvisor(options: RequestOptions = {}) {
  return get<HostConfigAdvisorReport>("/api/config-advisor/os", options);
}
