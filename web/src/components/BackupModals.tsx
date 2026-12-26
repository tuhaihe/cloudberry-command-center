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

import { useState } from "react";
import { Alert, Checkbox, Input, InputNumber, Radio, Select, Space, Typography } from "antd";
import {
  getBackup, getBackupObjects, previewBackup, previewRestore, startBackup, startRestore,
  type BackupRecord, type Operation, type OperationsStatus,
} from "../api/client";
import { afterPause, backupOptions, newBackupForm, newRestoreForm, restoreOptions, type RestoreForm } from "../backups";
import { useApi } from "../hooks/useApi";
import BackupOptionsFields, { Field, ObjectPicker, PluginField } from "./BackupOptionsFields";
import ErrorAlert from "./ErrorAlert";
import StartOperationModal from "./StartOperationModal";

const { Text } = Typography;

interface ModalProps {
  status: OperationsStatus | null;
  onStarted: (operation: Operation) => void;
  onClose: () => void;
}

/** Runs a backup now. `last` fills in the database and the directory. */
export function BackupNowModal({ last, ...props }: ModalProps & { last?: BackupRecord }) {
  const [form, setForm] = useState(() => newBackupForm(last));
  return (
    <StartOperationModal
      {...props}
      title="Back up now"
      okText="Start backup"
      previewKey={JSON.stringify(form)}
      loadPreview={(signal) => afterPause(signal, async () => previewBackup(backupOptions(form), { signal }))}
      start={(request) => startBackup(backupOptions(form), request)}
      options={<BackupOptionsFields value={form} onChange={setForm} />}
    />
  );
}

/** Restores one backup, into a new database by default. */
export function RestoreModal({ backup, ...props }: ModalProps & { backup: BackupRecord }) {
  const detail = useApi((signal) => getBackup(backup.timestamp, { signal }), [backup.timestamp]);
  const objects = useApi((signal) => getBackupObjects("", { signal }), []);
  // Until the user changes something, the name follows the list of databases.
  const [changed, setForm] = useState<RestoreForm | null>(null);
  const form = changed ?? newRestoreForm(backup, objects.data?.databases);
  const set = (changes: Partial<RestoreForm>) => setForm({ ...form, ...changes });
  const databases = (objects.data?.databases ?? []).filter((name) => name !== "postgres" && name !== "template1");
  const noContents = detail.data && !detail.data.contents;
  return (
    <StartOperationModal
      {...props}
      title={`Restore backup ${backup.timestamp} of ${backup.database}`}
      okText="Start restore"
      danger={form.target === "existing"}
      previewKey={JSON.stringify(form)}
      loadPreview={(signal) => afterPause(signal, async () => previewRestore(restoreOptions(backup, form), { signal }))}
      start={(request) => startRestore(restoreOptions(backup, form), request)}
      options={(
        <Space direction="vertical" size={12} style={{ width: "100%" }}>
          <ErrorAlert error={detail.error ?? objects.error} />
          <Field label="Into">
            <Radio.Group value={form.target} onChange={(event) => set({ target: event.target.value })}>
              <Radio value="new">A new database</Radio>
              <Radio value="existing">A database that exists</Radio>
            </Radio.Group>
          </Field>
          {form.target === "new" ? (
            <Input aria-label="Name of the new database" style={{ maxWidth: 360 }} value={form.newDatabase} onChange={(event) => set({ newDatabase: event.target.value })} />
          ) : (
            <>
              <Select showSearch aria-label="Database" placeholder="Choose a database" style={{ width: 360 }} loading={objects.loading}
                value={form.existingDatabase || undefined} options={databases.map((name) => ({ value: name, label: name }))}
                onChange={(existingDatabase) => set({ existingDatabase })} />
              <Radio.Group value={form.replaceRows} onChange={(event) => set({ replaceRows: event.target.value })}>
                <Space direction="vertical" size={4}>
                  <Radio value={false}>Create the objects. None of them may exist yet.</Radio>
                  <Radio value={true}>Replace the rows: empty the tables, then load the rows of the backup.</Radio>
                </Space>
              </Radio.Group>
            </>
          )}
          <Field label="What">
            <ObjectPicker value={form} objects={detail.data?.contents ?? null} loading={detail.loading} allLabel="Everything in the backup" onChange={set} />
          </Field>
          {noContents && form.scope !== "all" && (
            <Alert type="info" message="The list of objects in this backup cannot be read here." description={detail.data?.unchecked || detail.data?.problems.join(", ")} />
          )}
          {backup.plugin && <PluginField value={form.pluginConfig} onChange={(pluginConfig) => set({ pluginConfig })} />}
          <Space size={16} wrap align="center">
            <Space>
              <Text>Jobs</Text>
              <InputNumber aria-label="Jobs" min={1} max={64} precision={0} value={form.jobs} onChange={(jobs) => set({ jobs: jobs ?? 1 })} />
            </Space>
            <Checkbox checked={form.analyze} onChange={(event) => set({ analyze: event.target.checked })}>Run ANALYZE after the restore</Checkbox>
          </Space>
        </Space>
      )}
    />
  );
}
