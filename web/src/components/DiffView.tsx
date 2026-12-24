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

/** Shows a unified diff. The sign at the start says the same as the colour. */
export default function DiffView({ diff }: { diff: string }) {
  return (
    <pre className="mono diff-view" tabIndex={0} aria-label="Changes">
      {diff.replace(/\n$/, "").split("\n").slice(2).map((line, index) => (
        <div key={index} className={line.startsWith("+") ? "diff-added" : line.startsWith("-") ? "diff-removed" : undefined}>
          {line || " "}
        </div>
      ))}
    </pre>
  );
}
