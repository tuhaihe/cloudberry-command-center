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
import { Button, Dropdown, message } from "antd";
import { DownloadOutlined } from "@ant-design/icons";
import { fetchExport, type ExportFormat } from "../api/exports";

export function saveFile(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}

/** Download everything that matches the filters of a list, as CSV or JSON. */
export default function ExportButton({ urlFor }: { urlFor: (format: ExportFormat) => string }) {
  const [loading, setLoading] = useState(false);

  const handleExport = async (format: ExportFormat) => {
    setLoading(true);
    try {
      const file = await fetchExport(urlFor(format));
      saveFile(file.blob, file.filename);
      if (file.truncated) {
        message.warning("The file has only the newest 10,000 rows. Narrow the filters to export the rest.", 8);
      }
    } catch (err) {
      message.error(`Export failed: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setLoading(false);
    }
  };

  return (
    <Dropdown
      disabled={loading}
      menu={{
        items: [
          { key: "csv", label: "CSV" },
          { key: "json", label: "JSON" },
        ],
        onClick: ({ key }) => void handleExport(key === "json" ? "json" : "csv"),
      }}
    >
      <Button icon={<DownloadOutlined />} loading={loading}>
        Export
      </Button>
    </Dropdown>
  );
}
