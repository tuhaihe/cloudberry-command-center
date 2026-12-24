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

import { Alert, Typography } from "antd";
import type { DatabaseActivity } from "../api/client";
import { useTheme } from "../contexts/ThemeContext";
import { relaccessSetup } from "../tableInsights";
import { getCodeBlockStyle } from "../theme";

const { Text } = Typography;

/** Says how good the activity data of the databases is and how to improve it. */
export default function ActivitySetupAlert({ databases }: { databases: DatabaseActivity[] }) {
  const { mode } = useTheme();
  const limited = databases.flatMap((item) => {
    const setup = relaccessSetup(item.relaccess, item.database);
    return setup ? [{ ...item, setup }] : [];
  });
  const restarted = databases.filter((item) => item.restarted);
  return (
    <>
      {restarted.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="The observation started again in the last scan"
          description={restarted.map((item) => (
            <div key={item.database}>
              {item.database}: {item.restarted}
            </div>
          ))}
        />
      )}
      {limited.length > 0 && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={`Only approximate activity for ${limited.length === 1 ? limited[0]?.database : `${limited.length} databases`}`}
          description={
            <>
              <div>
                The statistics counters of the segments show that a table was used between two scans, but not when or by
                whom. Backups count as reads. The extension gp_relaccess_stats records the time and the user.
              </div>
              <details style={{ marginTop: 8 }}>
                <summary style={{ cursor: "pointer" }}>How to get exact times and users</summary>
                {limited.map((item) => (
                  <div key={item.database} style={{ marginTop: 8 }}>
                    <Text strong>{item.database}: </Text>
                    {item.setup.text}
                    {item.error && <div>{item.error}</div>}
                    {item.setup.steps.length > 0 && (
                      <pre style={{ ...getCodeBlockStyle(mode), margin: "4px 0 0" }}>{item.setup.steps.join("\n")}</pre>
                    )}
                  </div>
                ))}
                <div style={{ marginTop: 8 }}>
                  Command Center never installs an extension. The extension keeps new records in memory until the next
                  scan saves them, so a crash loses the records since then.
                </div>
              </details>
            </>
          }
        />
      )}
    </>
  );
}
