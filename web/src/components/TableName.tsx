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

import { Link } from "react-router-dom";
import { Tag } from "antd";
import { tableBrowserPath } from "../tableLinks";

/** schema.table with a link to its details. A partitioned table is one entry. */
export default function TableName({
  database,
  schema,
  table,
  partitions = 0,
}: {
  database: string;
  schema: string;
  table: string;
  partitions?: number;
}) {
  const name = `${schema}.${table}`;
  return (
    <span style={{ display: "flex", alignItems: "center", gap: 8 }}>
      <Link to={tableBrowserPath(database, schema, table)} title={name} style={{ minWidth: 0 }}>
        <span className="mono truncate" style={{ display: "block", maxWidth: 320 }}>{name}</span>
      </Link>
      {partitions > 0 && <Tag>{partitions.toLocaleString()} partitions</Tag>}
    </span>
  );
}
