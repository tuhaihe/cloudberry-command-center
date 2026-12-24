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

import type { CSSProperties, ReactNode } from "react";
import { Link } from "react-router-dom";
import { useCan } from "../hooks/useCan";
import { tableBrowserPath } from "../tableLinks";

interface PlanTextProps {
  text: string;
  database?: string;
  style?: CSSProperties;
}

// An index name, not "anything up to the next on": a pasted plan can have lines
// that would make that take very long.
const PLAN_TABLE_REF =
  /\b((?:Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan|Bitmap Index Scan|Tid Scan|Subquery Scan|Function Scan|Table Function Scan|Foreign Scan)(?: Backward)?(?: using (?:"(?:[^"]|"")+"|[^\s"]+))? on )((?:"(?:[^"]|"")+"|[A-Za-z_][\w$]*)(?:\.(?:"(?:[^"]|"")+"|[A-Za-z_][\w$]*))?)/g;

function splitQualifiedName(raw: string): { schema: string; table: string } | null {
  const parts: string[] = [];
  let current = "";
  let quoted = false;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i];
    if (quoted) {
      if (ch === '"') {
        if (raw[i + 1] === '"') {
          current += '"';
          i++;
        } else {
          quoted = false;
        }
      } else {
        current += ch;
      }
    } else if (ch === '"') {
      quoted = true;
    } else if (ch === ".") {
      parts.push(current);
      current = "";
    } else {
      current += ch;
    }
  }
  parts.push(current);
  if (parts.length !== 2) return null;
  return { schema: parts[0] ?? "", table: parts[1] ?? "" };
}

export default function PlanText({ text, database, style }: PlanTextProps) {
  const canOpenTables = useCan("viewAll");
  if (!text) return <pre style={style} />;
  const regex = new RegExp(PLAN_TABLE_REF.source, PLAN_TABLE_REF.flags);
  const nodes: ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = regex.exec(text)) !== null) {
    nodes.push(text.slice(lastIndex, match.index) + match[1]);
    const qualified = splitQualifiedName(match[2] ?? "");
    if (canOpenTables && database && qualified) {
      nodes.push(
        <Link
          key={`table-${match.index}`}
          to={tableBrowserPath(database, qualified.schema, qualified.table)}
          title="Open table details"
        >
          {match[2]}
        </Link>,
      );
    } else {
      nodes.push(match[2]);
    }
    lastIndex = match.index + match[0].length;
  }
  nodes.push(text.slice(lastIndex));
  return (
    <pre style={style}>
      {nodes.map((node, index) =>
        typeof node === "string" ? <span key={`text-${index}`}>{node}</span> : node,
      )}
    </pre>
  );
}
