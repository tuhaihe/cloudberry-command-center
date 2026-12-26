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

import { useMemo, type ReactNode } from "react";
import { Alert, Checkbox, Input, InputNumber, Radio, Select, Space, Typography } from "antd";
import { getBackupObjects, type BackupObjects, type BackupTable } from "../api/client";
import { useApi } from "../hooks/useApi";
import type { BackupForm } from "../backups";
import ErrorAlert from "./ErrorAlert";

const { Text } = Typography;

/** A label above a field, with a hint below. */
export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={label}>
      <div style={{ marginBottom: 4 }}>{label}</div>
      {children}
      {hint && <div><Text type="secondary" style={{ fontSize: 12 }}>{hint}</Text></div>}
    </div>
  );
}

interface Selection {
  scope: "all" | "schemas" | "tables";
  schemas: string[];
  tables: BackupTable[];
}

/** Chooses all objects, some schemas or some tables. */
export function ObjectPicker({ value, objects, loading, allLabel, noTables, onChange }: {
  value: Selection;
  objects: Pick<BackupObjects, "schemas" | "tables"> | null;
  loading?: boolean;
  allLabel: string;
  /** Why single tables cannot be chosen. */
  noTables?: string;
  onChange: (changes: Partial<Selection>) => void;
}) {
  // A name can have a dot, so the value is not "schema.name".
  const tableOptions = useMemo(
    () => (objects?.tables ?? []).map((table) => ({ value: JSON.stringify([table.schema, table.name]), label: `${table.schema}.${table.name}` })),
    [objects],
  );
  return (
    <Space direction="vertical" style={{ width: "100%" }}>
      <Radio.Group value={value.scope} onChange={(event) => onChange({ scope: event.target.value })}>
        <Radio value="all">{allLabel}</Radio>
        <Radio value="schemas">Some schemas</Radio>
        <Radio value="tables" disabled={!!noTables} title={noTables}>Some tables</Radio>
      </Radio.Group>
      {value.scope === "schemas" && (
        <Select mode="multiple" aria-label="Schemas" placeholder="Schemas" style={{ width: "100%" }} loading={loading} value={value.schemas}
          options={(objects?.schemas ?? []).map((name) => ({ value: name, label: name }))} onChange={(schemas) => onChange({ schemas })} />
      )}
      {value.scope === "tables" && (
        <Select mode="multiple" aria-label="Tables" placeholder="Tables" style={{ width: "100%" }} loading={loading} optionFilterProp="label"
          value={value.tables.map((table) => JSON.stringify([table.schema, table.name]))} options={tableOptions}
          onChange={(keys: string[]) => onChange({
            tables: keys.map((key) => {
              const [schema, name] = JSON.parse(key) as [string, string];
              return { schema, name };
            }),
          })} />
      )}
    </Space>
  );
}

/** The path of a plugin configuration that is already on the server. */
export function PluginField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  return (
    <Field label="Plugin configuration file"
      hint="A file that is on the coordinator already. Command Center reads only the name of the plugin from it and never shows or keeps its content.">
      <Input aria-label="Plugin configuration file" className="mono" placeholder="/home/gpadmin/s3-config.yaml" value={value}
        onChange={(event) => onChange(event.target.value)} />
    </Field>
  );
}

const levels = { gzip: 9, zstd: 19, none: 0 };

/** What to back up, how and to where. */
export default function BackupOptionsFields({ value, onChange }: { value: BackupForm; onChange: (value: BackupForm) => void }) {
  const { data, loading, error } = useApi((signal) => getBackupObjects(value.database, { signal }), [value.database]);
  const set = (changes: Partial<BackupForm>) => onChange({ ...value, ...changes });
  const incremental = value.type === "incremental";
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <ErrorAlert error={error} />
      <Space size={16} wrap align="start">
        <Field label="Database">
          <Select showSearch aria-label="Database" placeholder="Choose a database" style={{ width: 240 }} loading={loading} value={value.database || undefined}
            options={(data?.databases ?? []).map((name) => ({ value: name, label: name }))}
            onChange={(database) => set({ database, schemas: [], tables: [] })} />
        </Field>
        <Field label="Type">
          <Radio.Group value={value.type} optionType="button" options={[{ value: "full", label: "Full" }, { value: "incremental", label: "Incremental" }]}
            onChange={(event) => set({ type: event.target.value, ...(event.target.value === "incremental" && value.scope === "tables" ? { scope: "all" } : {}) })} />
        </Field>
      </Space>
      <Field label="What">
        <ObjectPicker value={value} objects={data} loading={loading} allLabel="The whole database" onChange={set}
          noTables={incremental ? "An incremental backup is for the whole database or for schemas." : undefined} />
      </Field>
      <Field label="Where">
        <Radio.Group value={value.place} onChange={(event) => set({ place: event.target.value })}>
          <Radio value="directory">Directory</Radio>
          <Radio value="plugin">Storage plugin</Radio>
          <Radio value="segments">Data directories of the segments</Radio>
        </Radio.Group>
      </Field>
      {value.place === "directory" && (
        <Field label="Backup directory" hint="The same path on the coordinator and on every segment host. Use storage that does not share disks with the database.">
          <Input aria-label="Backup directory" className="mono" placeholder="/backup" value={value.backupDir} onChange={(event) => set({ backupDir: event.target.value })} />
        </Field>
      )}
      {value.place === "plugin" && <PluginField value={value.pluginConfig ?? ""} onChange={(pluginConfig) => set({ pluginConfig })} />}
      <Space size={16} wrap align="start">
        <Field label="Compression">
          <Space.Compact>
            <Select aria-label="Compression" style={{ width: 110 }} value={value.compression} onChange={(compression) => set({ compression, compressionLevel: 1 })}
              options={["gzip", "zstd", "none"].map((name) => ({ value: name, label: name }))} />
            {value.compression !== "none" && (
              <InputNumber aria-label="Compression level" style={{ width: 80 }} min={1} max={levels[value.compression]} precision={0} value={value.compressionLevel}
                onChange={(level) => set({ compressionLevel: level ?? 1 })} />
            )}
          </Space.Compact>
        </Field>
        <Field label="Jobs" hint="Tables that are copied at the same time">
          <InputNumber aria-label="Jobs" min={1} max={64} precision={0} value={value.jobs} onChange={(jobs) => set({ jobs: jobs ?? 1 })} />
        </Field>
      </Space>
      <Space direction="vertical" size={4}>
        <Checkbox checked={incremental || value.leafPartitionData} disabled={incremental} onChange={(event) => set({ leafPartitionData: event.target.checked })}>
          Leaf partition data: one file for each leaf partition. Incremental backups can only continue such a backup.
        </Checkbox>
        <Checkbox checked={value.withStats} onChange={(event) => set({ withStats: event.target.checked })}>Include planner statistics</Checkbox>
      </Space>
      {incremental && <Alert type="info" message="Only append-optimized tables are backed up incrementally. Heap tables are written in full each time." />}
    </Space>
  );
}
