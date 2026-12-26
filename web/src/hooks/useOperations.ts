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

import { useApi } from "./useApi";
import { getOperations } from "../api/client";

/**
 * The operations of some kinds, the newest first. `active` is the one that runs
 * now: a page that was closed meanwhile finds it again.
 */
export function useOperations(kinds: string[]) {
  const { data, loading, error, refresh } = useApi(
    (signal) => getOperations({ signal }),
    [],
    (current) => (current?.operations.some((op) => op.state === "running") ? 3000 : 30000),
  );
  const operations = (data?.operations ?? []).filter((op) => kinds.includes(op.kind));
  return {
    status: data ? { enabled: data.enabled, available: data.available, reason: data.reason } : null,
    operations,
    active: operations.find((op) => op.state === "running") ?? null,
    loading,
    error,
    refresh,
  };
}
