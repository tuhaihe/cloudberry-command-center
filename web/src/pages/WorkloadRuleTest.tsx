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

import { useCallback, useEffect, useState } from "react";
import { Alert, Button, Typography } from "antd";
import { testWorkloadRule, type WorkloadRuleInput, type WorkloadRulePreview } from "../api/client";
import { formatDuration } from "../format";
import { CONDITIONS, formatConditionValue } from "./workloadRules";

const { Text } = Typography;

const MAX_LISTED = 10;

function sessions(count: number): string {
  return `${count.toLocaleString()} ${count === 1 ? "session" : "sessions"}`;
}

function Preview({ rule, preview }: { rule: WorkloadRuleInput; preview: WorkloadRulePreview }) {
  const hidden = preview.total - Math.min(preview.matches.length, MAX_LISTED);
  return (
    <Alert
      type={preview.total > 0 ? "warning" : "info"}
      showIcon
      message={preview.total > 0 ? `Matches ${sessions(preview.total)} now` : "Matches nothing now"}
      description={
        <>
          <div>The filters select {sessions(preview.inScope)}.</div>
          {Object.entries(preview.unknown).map(([type, count]) => (
            <div key={type}>{CONDITIONS[type]?.label ?? type} is not known for {sessions(count)}. An unknown value never matches.</div>
          ))}
          {preview.unseen > 0 && (
            <div>
              {sessions(preview.unseen)} {preview.unseen === 1 ? "runs" : "run"} a statement that Command Center did not see start. No rule for queries applies to it.
            </div>
          )}
          {preview.protected > 0 && (
            <div>{sessions(preview.protected)} of superusers would match too, but the rule leaves them alone.</div>
          )}
          {rule.forSeconds > 0 && preview.total > 0 && (
            <div>The rule would wait until this has lasted {formatDuration(rule.forSeconds)}.</div>
          )}
          {preview.matches.length > 0 && (
            <ul style={{ margin: "8px 0", paddingLeft: 18 }}>
              {preview.matches.slice(0, MAX_LISTED).map((match) => (
                <li key={match.sessId}>
                  <a
                    className="mono"
                    target="_blank"
                    rel="noreferrer"
                    href={match.ccnt ? `/query/${match.ssid}/${match.ccnt}` : `/session/${match.sessId}`}
                  >
                    {match.ccnt ? `query ${match.ssid}/${match.ccnt}` : `session ${match.sessId}`}
                  </a>{" "}
                  {match.user} · {match.database}:{" "}
                  {match.conditions
                    .map((item) => `${(CONDITIONS[item.type]?.label ?? item.type).toLowerCase()} ${formatConditionValue(item.type, item.value)}`)
                    .join(", ")}
                  {match.queryText && (
                    <Text type="secondary" className="mono" ellipsis style={{ fontSize: 12, display: "block" }}>{match.queryText}</Text>
                  )}
                </li>
              ))}
              {hidden > 0 && <li>and {hidden.toLocaleString()} more</li>}
            </ul>
          )}
          <Text type="secondary" style={{ fontSize: 12 }}>Checked at {new Date(preview.evaluatedAt).toLocaleTimeString()}. Nothing was changed.</Text>
        </>
      }
    />
  );
}

/** Shows what a rule matches at this moment. `ruleOf` reads the rule to test. */
export default function WorkloadRuleTest({ ruleOf, autoRun = false }: { ruleOf: () => WorkloadRuleInput; autoRun?: boolean }) {
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<{ rule: WorkloadRuleInput; preview: WorkloadRulePreview } | null>(null);
  const [error, setError] = useState<string | null>(null);

  const run = useCallback(async () => {
    const rule = ruleOf();
    setRunning(true);
    setError(null);
    try {
      setResult({ rule, preview: await testWorkloadRule(rule) });
    } catch (err) {
      setResult(null);
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setRunning(false);
    }
  }, [ruleOf]);

  useEffect(() => {
    if (autoRun) void run();
  }, [autoRun, run]);

  return (
    <div>
      <Button loading={running} onClick={() => void run()} style={{ marginBottom: 8 }}>
        {result ? "Test again" : "Test now"}
      </Button>
      <div aria-live="polite">
        {error && <Alert type="error" showIcon message="The test failed" description={error} />}
        {!error && !result && (
          <Text type="secondary" style={{ display: "block" }}>
            {running ? "Reading the sessions…" : "Shows which sessions and queries the rule matches at this moment. Nothing is changed."}
          </Text>
        )}
        {result && <Preview rule={result.rule} preview={result.preview} />}
      </div>
    </div>
  );
}
