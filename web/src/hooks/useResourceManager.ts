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

import { getResourceManager } from "../api/client";
import { useApi } from "./useApi";
import { useCan } from "./useCan";

export function useResourceManager() {
  const canViewAll = useCan("viewAll");
  const result = useApi(
    (signal) => (canViewAll ? getResourceManager({ signal }) : Promise.resolve(null)),
    [canViewAll],
  );
  const mode = result.data?.resourceManager;
  return {
    ...result,
    // Keep resource group fields while the mode is still loading, may not be
    // read by this user or could
    // not be read, so resource group clusters do not flicker and a failed
    // lookup falls back to the previous view. The server also rejects
    // moving a query when the cluster does not use resource groups.
    usesResourceGroups: mode === undefined || ["group", "group-v2"].includes(mode),
  };
}
