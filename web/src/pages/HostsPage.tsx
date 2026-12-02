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

import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ArrowDown, ArrowUp, ArrowUpDown, ChevronLeft, ChevronRight, RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import {
  getHostRunningQueries,
  getHostsRunningQueries,
  type DataQuality,
  type HostRunningQueriesResponse,
  type HostRunningQueryInfo,
  type RunningHostInfo,
} from "@/api/client";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

const HOST_DETAIL_PAGE_SIZE = 50;

/** Format bytes into a human-readable string. */
function formatBytes(value?: number | null): string {
  if (!value && value !== 0) return "—";
  const v = Number(value);
  if (v === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(v) / Math.log(1024)), units.length - 1);
  return `${(v / Math.pow(1024, i)).toFixed(i ? 1 : 0)} ${units[i]}`;
}

function DataQualityBadge({ dq }: { dq: DataQuality | null | undefined }) {
  if (!dq) return <span className="text-muted-foreground">—</span>;
  const { segmentsReceived, segmentsExpected, freshnessMs } = dq;
  const pct = segmentsExpected > 0 ? Math.round((segmentsReceived / segmentsExpected) * 100) : 100;
  const variant = pct === 100 ? "secondary" : pct > 50 ? "outline" : "destructive";
  const ageSec = Math.round(freshnessMs / 1000);
  return (
    <Badge variant={variant} className="tabular-nums" title={`${ageSec}s ago`}>
      {segmentsReceived}/{segmentsExpected} ({pct}%, {ageSec}s)
    </Badge>
  );
}

function firstWord(value?: string | null): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  return trimmed.split(/\s+/, 1)[0] ?? "—";
}

function queryPreview(value?: string | null): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  return trimmed.length > 100 ? `${trimmed.slice(0, 100)}…` : trimmed;
}

/** CPU usage badge: destructive above 80%, outlined above 50%. */
function CpuUsageBadge({ value }: { value: number }) {
  const pct = Math.max(0, Math.min(Math.round(value * 100), 100));
  const variant = pct > 80 ? "destructive" : pct > 50 ? "outline" : "secondary";
  return (
    <Badge variant={variant} className="tabular-nums">
      {pct}%
    </Badge>
  );
}

/** Text with a tooltip showing the full value. */
function TipText({ tip, className, children }: { tip: string; className?: string; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className={cn("block truncate", className)}>{children}</span>
      </TooltipTrigger>
      <TooltipContent className="max-w-md font-mono text-xs break-words whitespace-pre-wrap">{tip}</TooltipContent>
    </Tooltip>
  );
}

type DetailCol = { key: string; title: string; width: number; className?: string; render: (r: HostRunningQueryInfo) => React.ReactNode };

const linkClass = "font-mono underline-offset-4 hover:underline";
const stop = (e: React.MouseEvent) => e.stopPropagation();

const detailColumns: DetailCol[] = [
  {
    key: "ssid",
    title: "Session",
    width: 110,
    render: (r) => {
      const v = r.queryKey?.ssid;
      return v !== undefined ? (
        <Link to={`/session/${v}`} onClick={stop} className={linkClass}>
          {v}
        </Link>
      ) : (
        "—"
      );
    },
  },
  {
    key: "ccnt",
    title: "CCNT",
    width: 90,
    render: (r) => {
      const ssid = r.queryKey?.ssid;
      const ccnt = r.queryKey?.ccnt;
      if (ccnt === undefined || ccnt <= 0) return <Badge variant="outline">Unset</Badge>;
      if (ssid === undefined) return <span className="font-mono">{ccnt}</span>;
      return (
        <Link to={`/query/${ssid}/${ccnt}`} onClick={stop} className={linkClass}>
          {ccnt}
        </Link>
      );
    },
  },
  { key: "userName", title: "User", width: 120, render: (r) => r.userName || "—" },
  {
    key: "state",
    title: "State",
    width: 160,
    render: (r) => (
      <div className="flex min-w-0 items-center gap-1">
        {r.isIdle && <Badge variant="secondary">Idle process</Badge>}
        <TipText tip={r.state || "—"}>{firstWord(r.state)}</TipText>
      </div>
    ),
  },
  { key: "dbName", title: "Database", width: 120, render: (r) => r.dbName || "—" },
  {
    key: "queryText",
    title: "Query",
    width: 360,
    render: (r) =>
      r.isIdle ? (
        <span className="text-muted-foreground">—</span>
      ) : (
        <TipText tip={r.queryText || "—"} className="font-mono text-xs">
          {queryPreview(r.queryText)}
        </TipText>
      ),
  },
  {
    key: "cpu",
    title: "CPU ticks",
    width: 110,
    className: "text-right tabular-nums",
    render: (r) => (r.runtimeMetrics?.utime ?? 0) + (r.runtimeMetrics?.stime ?? 0),
  },
  { key: "rss", title: "Memory RSS", width: 120, className: "text-right tabular-nums", render: (r) => formatBytes(r.runtimeMetrics?.vmRss ?? 0) },
  {
    key: "disk",
    title: "Disk R/W",
    width: 170,
    className: "text-right tabular-nums",
    render: (r) => `${formatBytes(r.runtimeMetrics?.procIo?.readBytes ?? 0)} / ${formatBytes(r.runtimeMetrics?.procIo?.writeBytes ?? 0)}`,
  },
  { key: "spill", title: "Spill", width: 110, className: "text-right tabular-nums", render: (r) => formatBytes(r.runtimeMetrics?.procSpill?.size ?? 0) },
  { key: "skew", title: "Skew", width: 90, className: "text-right tabular-nums", render: (r) => (r.skew?.skew !== undefined ? r.skew.skew.toFixed(2) : "—") },
  { key: "dataQuality", title: "Data quality", width: 170, render: (r) => <DataQualityBadge dq={r.dataQuality} /> },
];

function HostQueriesExpandedRow({ hostName }: { hostName: string }) {
  const navigate = useNavigate();
  const [data, setData] = useState<HostRunningQueriesResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<string[]>([""]);

  const load = useCallback(() => {
    const pageToken = pageTokens[page - 1] ?? "";
    setLoading(true);
    setError(null);
    getHostRunningQueries(hostName, {
      pageSize: HOST_DETAIL_PAGE_SIZE,
      pageToken,
    })
      .then((response) => {
        setData(response);
        if (response.nextPageToken) {
          setPageTokens((prev) => {
            if (prev[page] === response.nextPageToken) return prev;
            const next = prev.slice(0, page);
            next[page] = response.nextPageToken;
            return next;
          });
        }
      })
      .catch((err: unknown) => {
        setError(err instanceof Error ? err : new Error(String(err)));
      })
      .finally(() => {
        setLoading(false);
      });
  }, [hostName, page, pageTokens]);

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hostName, page]);

  const openProcInfo = (row: HostRunningQueryInfo) => {
    const ssid = row.queryKey?.ssid;
    if (ssid === undefined) return;
    const params = new URLSearchParams({ hostname: hostName, ssid: String(ssid) });
    const ccnt = row.queryKey?.ccnt;
    if (ccnt !== undefined && ccnt > 0) params.set("ccnt", String(ccnt));
    navigate(`/procfs/pid-proc-info?${params.toString()}`);
  };

  const rows = data?.queries ?? [];
  const hasNext = Boolean(data?.nextPageToken);
  const minWidth = detailColumns.reduce((s, c) => s + c.width, 0);

  return (
    <div className="flex flex-col gap-3 p-4">
      <ErrorAlert error={error} />
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="outline" size="sm" onClick={load} disabled={loading}>
          <RefreshCw className={cn(loading && "animate-spin")} />
          Refresh details
        </Button>
        <span className="text-sm text-muted-foreground">
          <span className="font-mono">{data?.hostName ?? hostName}</span> · {rows.length} rows
        </span>
      </div>
      <div className="overflow-hidden rounded-lg border bg-card">
        <Table className="table-fixed" style={{ minWidth }}>
          <colgroup>
            {detailColumns.map((c) => (
              <col key={c.key} style={{ width: c.width }} />
            ))}
          </colgroup>
          <TableHeader>
            <TableRow>
              {detailColumns.map((c) => (
                <TableHead key={c.key} className={c.className}>
                  {c.title}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && !data ? (
              <TableSkeletonRows rows={3} columns={detailColumns.length} />
            ) : rows.length === 0 ? (
              <TableEmptyRow columns={detailColumns.length}>No running queries on this host.</TableEmptyRow>
            ) : (
              rows.map((r) => {
                const clickable = r.queryKey?.ssid !== undefined;
                return (
                  <TableRow
                    key={`${r.queryKey?.ssid ?? ""}-${r.queryKey?.ccnt ?? ""}-${r.isIdle}`}
                    className={cn(clickable && "cursor-pointer", loading && "opacity-60")}
                    onClick={() => openProcInfo(r)}
                  >
                    {detailColumns.map((c) => (
                      <TableCell key={c.key} className={cn("truncate", c.className)}>
                        {c.render(r)}
                      </TableCell>
                    ))}
                  </TableRow>
                );
              })
            )}
          </TableBody>
        </Table>
      </div>
      <div className="flex items-center justify-end gap-2 text-sm">
        <span className="tabular-nums text-muted-foreground">Page {page}</span>
        <Button
          variant="outline"
          size="icon-sm"
          aria-label="Previous page"
          disabled={page <= 1 || loading}
          onClick={() => setPage((prev) => Math.max(1, prev - 1))}
        >
          <ChevronLeft />
        </Button>
        <Button variant="outline" size="icon-sm" aria-label="Next page" disabled={!hasNext || loading} onClick={() => setPage((prev) => prev + 1)}>
          <ChevronRight />
        </Button>
      </div>
    </div>
  );
}

type HostCol = {
  key: string;
  title: string;
  width: number;
  className?: string;
  render: (r: RunningHostInfo) => React.ReactNode;
  sort?: (a: RunningHostInfo, b: RunningHostInfo) => number;
};

const num = "text-right tabular-nums";

const hostColumns: HostCol[] = [
  {
    key: "hostName",
    title: "Host",
    width: 200,
    render: (r) => (
      <span className="font-mono" title={r.hostName}>
        {r.hostName}
      </span>
    ),
    sort: (a, b) => a.hostName.localeCompare(b.hostName),
  },
  {
    key: "segindex",
    title: "Segments",
    width: 110,
    render: (r) => <Badge variant="secondary" className="tabular-nums">{r.segindex.length}</Badge>,
    sort: (a, b) => a.segindex.length - b.segindex.length,
  },
  { key: "cpuUsage", title: "CPU %", width: 100, render: (r) => <CpuUsageBadge value={r.cpuUsage} />, sort: (a, b) => a.cpuUsage - b.cpuUsage },
  { key: "avg5", title: "Load 5m", width: 110, className: num, render: (r) => r.avg5.toFixed(2), sort: (a, b) => a.avg5 - b.avg5 },
  { key: "totalSessions", title: "Total sessions", width: 140, className: num, render: (r) => r.totalSessions, sort: (a, b) => a.totalSessions - b.totalSessions },
  { key: "activeQueries", title: "Active queries", width: 140, className: num, render: (r) => r.activeQueries, sort: (a, b) => a.activeQueries - b.activeQueries },
  { key: "activeSlices", title: "Active slices", width: 130, className: num, render: (r) => r.activeSlices, sort: (a, b) => a.activeSlices - b.activeSlices },
  { key: "memoryUsage", title: "Memory RSS", width: 130, className: num, render: (r) => formatBytes(r.memoryUsage), sort: (a, b) => a.memoryUsage - b.memoryUsage },
  { key: "diskReads", title: "Disk reads", width: 120, className: num, render: (r) => formatBytes(r.diskReads), sort: (a, b) => a.diskReads - b.diskReads },
  { key: "diskWrites", title: "Disk writes", width: 120, className: num, render: (r) => formatBytes(r.diskWrites), sort: (a, b) => a.diskWrites - b.diskWrites },
  { key: "spillBytes", title: "Spill", width: 110, className: num, render: (r) => formatBytes(r.spillBytes), sort: (a, b) => a.spillBytes - b.spillBytes },
  {
    key: "skew",
    title: "Skew",
    width: 100,
    className: num,
    render: (r) => (r.skew?.skew !== undefined ? r.skew.skew.toFixed(2) : "—"),
    sort: (a, b) => (a.skew?.skew ?? 0) - (b.skew?.skew ?? 0),
  },
  { key: "dataQuality", title: "Data quality", width: 170, render: (r) => <DataQualityBadge dq={r.dataQuality} /> },
];

export default function HostsPage() {
  const { data, loading, error, refresh } = useApi(() => getHostsRunningQueries(), []);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [sort, setSort] = useState<{ key: string; dir: "asc" | "desc" } | null>(null);

  const toggleExpanded = (hostName: string) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(hostName)) next.delete(hostName);
      else next.add(hostName);
      return next;
    });

  const cycleSort = (key: string) =>
    setSort((s) => (s?.key !== key ? { key, dir: "asc" } : s.dir === "asc" ? { key, dir: "desc" } : null));

  const rows = useMemo(() => {
    const list = [...(data?.hosts ?? [])];
    const col = sort && hostColumns.find((c) => c.key === sort.key);
    if (sort && col?.sort) {
      const sign = sort.dir === "asc" ? 1 : -1;
      const cmp = col.sort;
      list.sort((a, b) => sign * cmp(a, b));
    }
    return list;
  }, [data?.hosts, sort]);

  const colCount = hostColumns.length + 1;
  const minWidth = 48 + hostColumns.reduce((s, c) => s + c.width, 0);
  const sticky = "sticky z-[1] bg-card";

  return (
    <>
      <PageHeader
        title="Hosts"
        description="Per-host resource usage and running queries. Expand a host to see its queries."
        actions={
          <Button variant="outline" onClick={refresh} disabled={loading}>
            <RefreshCw className={cn(loading && "animate-spin")} />
            Refresh
          </Button>
        }
      />
      <ErrorAlert error={error} />

      <Card className="gap-0 overflow-hidden py-0">
        <Table className="table-fixed" style={{ minWidth }}>
          <colgroup>
            <col style={{ width: 48 }} />
            {hostColumns.map((c) => (
              <col key={c.key} style={{ width: c.width }} />
            ))}
          </colgroup>
          <TableHeader>
            <TableRow>
              <TableHead className={cn(sticky, "left-0")} />
              {hostColumns.map((c, i) => {
                const active = sort?.key === c.key ? sort.dir : null;
                const SortIcon = active === "asc" ? ArrowUp : active === "desc" ? ArrowDown : ArrowUpDown;
                return (
                  <TableHead key={c.key} className={cn(c.className, i === 0 && cn(sticky, "left-12"))}>
                    {c.sort ? (
                      <Button
                        variant="ghost"
                        size="sm"
                        className={cn(c.className?.includes("text-right") ? "-mr-2.5" : "-ml-2.5")}
                        onClick={() => cycleSort(c.key)}
                      >
                        {c.title}
                        <SortIcon className={cn(!active && "text-muted-foreground")} />
                      </Button>
                    ) : (
                      c.title
                    )}
                  </TableHead>
                );
              })}
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && !data ? (
              <TableSkeletonRows rows={5} columns={colCount} />
            ) : rows.length === 0 ? (
              <TableEmptyRow columns={colCount}>No hosts.</TableEmptyRow>
            ) : (
              rows.map((r) => {
                const isOpen = expanded.has(r.hostName);
                return (
                  <Fragment key={r.hostName}>
                    <TableRow
                      data-state={isOpen ? "selected" : undefined}
                      className={cn("group cursor-pointer", loading && "opacity-60")}
                      onClick={() => toggleExpanded(r.hostName)}
                    >
                      <TableCell className={cn(sticky, "left-0 group-hover:bg-muted group-data-[state=selected]:bg-muted")}>
                        <Button
                          variant="ghost"
                          size="icon-xs"
                          aria-label={isOpen ? "Collapse host" : "Expand host"}
                          aria-expanded={isOpen}
                          onClick={(e) => {
                            e.stopPropagation();
                            toggleExpanded(r.hostName);
                          }}
                        >
                          <ChevronRight className={cn("transition-transform", isOpen && "rotate-90")} />
                        </Button>
                      </TableCell>
                      {hostColumns.map((c, i) => (
                        <TableCell
                          key={c.key}
                          className={cn(
                            "truncate",
                            c.className,
                            i === 0 && cn(sticky, "left-12 group-hover:bg-muted group-data-[state=selected]:bg-muted"),
                          )}
                        >
                          {c.render(r)}
                        </TableCell>
                      ))}
                    </TableRow>
                    {isOpen && (
                      <TableRow className="hover:bg-transparent">
                        <TableCell colSpan={colCount} className="bg-muted/30 p-0 whitespace-normal">
                          <HostQueriesExpandedRow hostName={r.hostName} />
                        </TableCell>
                      </TableRow>
                    )}
                  </Fragment>
                );
              })
            )}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
