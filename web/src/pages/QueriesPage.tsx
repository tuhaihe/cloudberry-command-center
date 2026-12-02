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

import { useState, useCallback, useEffect, useMemo } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { ArrowDown, ArrowUp, ArrowUpDown, OctagonX, RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { useResourceManager } from "@/hooks/useResourceManager";
import { getQueries, terminateQuery, type QueryInfo, type GetQueriesParams } from "@/api/client";
import ConfirmDialog from "@/components/ConfirmDialog";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import QueryStatusBadge from "@/components/QueryStatusBadge";
import ResourceManagerNotice from "@/components/ResourceManagerNotice";
import SearchInput from "@/components/SearchInput";
import TablePagination from "@/components/TablePagination";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";

type Col = { key: string; title: string; width: number; className?: string; render: (r: QueryInfo) => React.ReactNode };

const text = (v: unknown) => (v === undefined || v === null || v === "" ? "—" : String(v));

function buildColumns(usesResourceGroups: boolean): Col[] {
  return [
    { key: "queryText", title: "Query text", width: 360, className: "font-mono text-xs", render: (r) => <span title={r.queryText}>{text(r.queryText)}</span> },
    { key: "user", title: "User", width: 120, render: (r) => text(r.user) },
    { key: "database", title: "Database", width: 120, render: (r) => text(r.database) },
    { key: "status", title: "Status", width: 110, render: (r) => <QueryStatusBadge status={r.status ?? ""} /> },
    { key: "queryDurationSeconds", title: "Duration (s)", width: 120, className: "text-right tabular-nums", render: (r) => (r.queryDurationSeconds ?? 0).toFixed(1) },
    ...(usesResourceGroups ? [{ key: "rsgName", title: "Resource group", width: 140, render: (r: QueryInfo) => text(r.rsgName) }] : []),
    { key: "host", title: "Host", width: 140, render: (r) => text(r.host) },
    { key: "pid", title: "PID", width: 90, className: "tabular-nums", render: (r) => text(r.pid) },
    { key: "state", title: "Session state", width: 130, render: (r) => text(r.state) },
    { key: "queryStart", title: "Query start", width: 190, render: (r) => text(r.queryStart) },
    { key: "waitEventType", title: "Wait event type", width: 140, render: (r) => text(r.waitEventType) },
    { key: "waitEvent", title: "Wait event", width: 140, render: (r) => text(r.waitEvent) },
    { key: "runningQueryLevel", title: "Level", width: 70, render: (r) => text(r.runningQueryLevel) },
    { key: "runningQuerySlices", title: "Slices", width: 70, render: (r) => text(r.runningQuerySlices) },
    { key: "runningQueryError", title: "Error", width: 160, render: (r) => text(r.runningQueryError) },
    {
      key: "sessId",
      title: "Session",
      width: 100,
      render: (r) => (
        <Link to={`/session/${r.sessionKey?.sessId}`} className="font-mono underline-offset-4 hover:underline">
          {r.sessionKey?.sessId}
        </Link>
      ),
    },
  ];
}

export default function QueriesPage() {
  const resourceManager = useResourceManager();
  const { usesResourceGroups } = resourceManager;
  const [pageSize, setPageSize] = useState(50);
  const [filterUser, setFilterUser] = useState("");
  const [filterDatabase, setFilterDatabase] = useState("");
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<Record<number, string>>({ 1: "" });
  const [sortDir, setSortDir] = useState<"asc" | "desc" | null>(null);
  const [toKill, setToKill] = useState<{ ssid: number; ccnt: number } | null>(null);

  const resetPagination = useCallback(() => {
    setPage(1);
    setPageTokens({ 1: "" });
  }, []);

  const buildParams = useCallback((): GetQueriesParams => {
    const filters: Record<string, string> = {};
    if (filterUser) filters["filter_user"] = filterUser;
    if (filterDatabase) filters["filter_database"] = filterDatabase;
    return { pageSize, pageToken: pageTokens[page] ?? "", filters };
  }, [pageSize, filterUser, filterDatabase, page, pageTokens]);

  const { data, loading, error, refresh } = useApi(() => getQueries(buildParams()), [pageSize, filterUser, filterDatabase, page, pageTokens]);

  useEffect(() => {
    const nextToken = data?.nextPageToken;
    if (!nextToken) return;
    setPageTokens((prev) => (prev[page + 1] === nextToken ? prev : { ...prev, [page + 1]: nextToken }));
  }, [data?.nextPageToken, page]);

  const columns = useMemo(() => buildColumns(usesResourceGroups), [usesResourceGroups]);
  const rows = useMemo(() => {
    const list = [...(data?.queries ?? [])];
    if (sortDir) {
      const sign = sortDir === "asc" ? 1 : -1;
      list.sort((a, b) => sign * ((a.queryDurationSeconds ?? 0) - (b.queryDurationSeconds ?? 0)));
    }
    return list;
  }, [data?.queries, sortDir]);

  const total = Number(data?.totalCount ?? 0);
  const colCount = columns.length + 2;
  const minWidth = 120 + 100 + columns.reduce((s, c) => s + c.width, 0);

  const confirmKill = async () => {
    if (!toKill) return;
    const { ssid, ccnt } = toKill;
    setToKill(null);
    try {
      await terminateQuery(ssid, ccnt);
      toast.success(`Query ${ssid}/${ccnt} terminated`);
      refresh();
    } catch (err) {
      toast.error("Failed to terminate query", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const SortIcon = sortDir === "asc" ? ArrowUp : sortDir === "desc" ? ArrowDown : ArrowUpDown;
  const sticky = "sticky z-[1] bg-card";

  return (
    <>
      <ResourceManagerNotice mode={resourceManager.data?.resourceManager} error={resourceManager.error} />
      <PageHeader
        title="Queries"
        description="Running and recently finished queries"
        actions={
          <Button variant="outline" onClick={refresh} disabled={loading}>
            <RefreshCw className={cn(loading && "animate-spin")} />
            Refresh
          </Button>
        }
      />
      <ErrorAlert error={error} />

      <div className="flex flex-wrap items-center gap-2">
        <SearchInput placeholder="Filter by user…" onSearch={(v) => { setFilterUser(v); resetPagination(); }} />
        <SearchInput placeholder="Filter by database…" onSearch={(v) => { setFilterDatabase(v); resetPagination(); }} />
      </div>

      <Card className="gap-0 overflow-hidden py-0">
        <Table className="table-fixed" style={{ minWidth }}>
          <colgroup>
            <col style={{ width: 120 }} />
            {columns.map((c) => <col key={c.key} style={{ width: c.width }} />)}
            <col style={{ width: 100 }} />
          </colgroup>
          <TableHeader>
            <TableRow>
              <TableHead className={cn(sticky, "left-0")}>SSID/CCNT</TableHead>
              {columns.map((c) => (
                <TableHead key={c.key} className={c.className?.replace("font-mono text-xs", "")}>
                  {c.key === "queryDurationSeconds" ? (
                    <Button
                      variant="ghost"
                      size="sm"
                      className="-mr-2.5"
                      onClick={() => setSortDir((d) => (d === null ? "desc" : d === "desc" ? "asc" : null))}
                    >
                      {c.title}
                      <SortIcon />
                    </Button>
                  ) : (
                    c.title
                  )}
                </TableHead>
              ))}
              <TableHead className={cn(sticky, "right-0")} />
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && !data ? (
              <TableSkeletonRows rows={8} columns={colCount} />
            ) : rows.length === 0 ? (
              <TableEmptyRow columns={colCount}>No queries.</TableEmptyRow>
            ) : (
              rows.map((r) => {
                const ssid = r.queryKey?.ssid ?? 0;
                const ccnt = r.queryKey?.ccnt ?? 0;
                return (
                  <TableRow key={`${ssid}-${ccnt}`} className={cn("group", loading && "opacity-60")}>
                    <TableCell className={cn(sticky, "left-0 font-mono group-hover:bg-muted")}>
                      <Link to={`/query/${ssid}/${ccnt}`} className="font-medium underline-offset-4 hover:underline">
                        {ssid}/{ccnt}
                      </Link>
                    </TableCell>
                    {columns.map((c) => (
                      <TableCell key={c.key} className={cn("truncate", c.className)}>
                        {c.render(r)}
                      </TableCell>
                    ))}
                    <TableCell className={cn(sticky, "right-0 group-hover:bg-muted")}>
                      <Button variant="destructive" size="sm" onClick={() => setToKill({ ssid, ccnt })}>
                        <OctagonX />
                        Kill
                      </Button>
                    </TableCell>
                  </TableRow>
                );
              })
            )}
          </TableBody>
        </Table>
      </Card>

      <TablePagination
        total={total}
        totalLabel="queries"
        page={page}
        pageSize={pageSize}
        canNext={pageTokens[page + 1] !== undefined && page < Math.ceil(total / pageSize)}
        onPageChange={setPage}
        onPageSizeChange={(n) => { setPageSize(n); resetPagination(); }}
      />

      <ConfirmDialog
        open={toKill !== null}
        onOpenChange={(o) => !o && setToKill(null)}
        title="Terminate query?"
        description={`Query ${toKill?.ssid}/${toKill?.ccnt} will be cancelled on all segments. This cannot be undone.`}
        confirmText="Terminate"
        destructive
        onConfirm={confirmKill}
      />
    </>
  );
}
