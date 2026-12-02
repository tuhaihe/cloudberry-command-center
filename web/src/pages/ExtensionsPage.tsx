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

import { useMemo, useState } from "react";
import { RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { getExtensions, getDatabases, type PgExtensionInfo } from "@/api/client";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import TablePagination from "@/components/TablePagination";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";

const ALL_DATABASES = "__all__";

type ExtensionRow = PgExtensionInfo & { databaseName: string };

const columns: { key: string; title: string; width?: number; className?: string; render: (r: ExtensionRow) => React.ReactNode }[] = [
  { key: "databaseName", title: "Database", width: 180, render: (r) => r.databaseName },
  { key: "name", title: "Extension", width: 200, className: "font-mono", render: (r) => r.name },
  {
    key: "installedVersion",
    title: "Installed version",
    width: 150,
    render: (r) => (r.installedVersion ? <Badge variant="secondary" className="font-mono">{r.installedVersion}</Badge> : "—"),
  },
  {
    key: "defaultVersion",
    title: "Default version",
    width: 150,
    render: (r) => (r.defaultVersion ? <Badge variant="outline" className="font-mono">{r.defaultVersion}</Badge> : "—"),
  },
  {
    key: "comment",
    title: "Description",
    className: "text-muted-foreground",
    render: (r) => <span title={r.comment}>{r.comment || "—"}</span>,
  },
];

export default function ExtensionsPage() {
  const [selectedDb, setSelectedDb] = useState<string | undefined>(undefined);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(50);

  const databases = useApi(() => getDatabases(), []);
  const extensions = useApi(() => getExtensions(selectedDb), [selectedDb]);

  const allExtensions = useMemo(() => {
    const list: ExtensionRow[] = [];
    extensions.data?.databases?.forEach((db) => {
      db.extensions?.forEach((ext) => {
        list.push({ ...ext, databaseName: db.databaseName });
      });
    });
    return list;
  }, [extensions.data]);

  const total = allExtensions.length;
  const pageCount = Math.max(1, Math.ceil(total / pageSize));
  const currentPage = Math.min(page, pageCount);
  const pageRows = allExtensions.slice((currentPage - 1) * pageSize, currentPage * pageSize);

  return (
    <>
      <PageHeader
        title="Extensions"
        description="Installed and available extensions per database"
        actions={
          <Button variant="outline" onClick={extensions.refresh} disabled={extensions.loading}>
            <RefreshCw className={cn(extensions.loading && "animate-spin")} />
            Refresh
          </Button>
        }
      />
      <ErrorAlert error={databases.error} />
      <ErrorAlert error={extensions.error} />

      <div className="flex flex-wrap items-center gap-2">
        <Select
          value={selectedDb ?? ALL_DATABASES}
          onValueChange={(v) => {
            setSelectedDb(v === ALL_DATABASES ? undefined : v);
            setPage(1);
          }}
          disabled={databases.loading}
        >
          <SelectTrigger className="w-64">
            <SelectValue placeholder="All databases" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL_DATABASES}>All databases</SelectItem>
            {(databases.data?.databases?.length ?? 0) > 0 && <SelectSeparator />}
            {databases.data?.databases?.map((db) => (
              <SelectItem key={db} value={db}>
                {db}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      <Card className="gap-0 overflow-hidden py-0">
        <Table className="table-fixed" style={{ minWidth: 900 }}>
          <colgroup>
            {columns.map((c) => (
              <col key={c.key} style={c.width ? { width: c.width } : undefined} />
            ))}
          </colgroup>
          <TableHeader>
            <TableRow>
              {columns.map((c) => (
                <TableHead key={c.key}>{c.title}</TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {extensions.loading && !extensions.data ? (
              <TableSkeletonRows rows={8} columns={columns.length} />
            ) : pageRows.length === 0 ? (
              <TableEmptyRow columns={columns.length}>No extensions.</TableEmptyRow>
            ) : (
              pageRows.map((r) => (
                <TableRow key={`${r.databaseName}-${r.name}`} className={cn(extensions.loading && "opacity-60")}>
                  {columns.map((c) => (
                    <TableCell key={c.key} className={cn("truncate", c.className)}>
                      {c.render(r)}
                    </TableCell>
                  ))}
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </Card>

      <TablePagination
        total={total}
        totalLabel="extensions"
        page={currentPage}
        pageSize={pageSize}
        canNext={currentPage < pageCount}
        onPageChange={setPage}
        onPageSizeChange={(n) => {
          setPageSize(n);
          setPage(1);
        }}
      />
    </>
  );
}
