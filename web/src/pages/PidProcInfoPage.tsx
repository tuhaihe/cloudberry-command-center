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

import { useCallback, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { ArrowDown, ArrowLeft, ArrowUp, ArrowUpDown, ChevronLeft, ChevronRight, RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { getPidProcInfo, type GpPidProcInfo, type PidProcInfoResponse } from "@/api/client";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";

const PAGE_SIZE = 50;

function numberValue(value?: string | number | null): number {
  if (value === undefined || value === null) return 0;
  const n = Number(value);
  return Number.isFinite(n) ? n : 0;
}

function cpu(row: GpPidProcInfo): number {
  return (row.procStat?.utime ?? 0) + (row.procStat?.stime ?? 0);
}

function formatBytes(value?: number | null): string {
  if (!value) return "0 B";
  if (value >= 1073741824) return `${(value / 1073741824).toFixed(2)} GB`;
  if (value >= 1048576) return `${(value / 1048576).toFixed(2)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(2)} KB`;
  return `${value} B`;
}

type Col = {
  key: string;
  title: string;
  width: number;
  className?: string;
  render: (r: GpPidProcInfo) => React.ReactNode;
  sort?: (a: GpPidProcInfo, b: GpPidProcInfo) => number;
};

const num = "text-right tabular-nums";

const columns: Col[] = [
  { key: "pid", title: "PID", width: 110, className: "font-mono", render: (r) => r.pid },
  {
    key: "gpSegmentId",
    title: "Segindex",
    width: 110,
    className: "tabular-nums",
    render: (r) => r.gpSegmentId,
    sort: (a, b) => numberValue(a.gpSegmentId) - numberValue(b.gpSegmentId),
  },
  { key: "sessId", title: "Session", width: 110, className: "font-mono", render: (r) => r.sessId },
  { key: "ccnt", title: "CCNT", width: 90, className: "font-mono", render: (r) => (r.ccnt >= 0 ? r.ccnt : "—") },
  { key: "sliceId", title: "Slice", width: 90, className: "tabular-nums", render: (r) => r.sliceId },
  { key: "state", title: "State", width: 110, render: (r) => (r.state ? <Badge variant="secondary">{r.state}</Badge> : "—") },
  { key: "cpu", title: "CPU", width: 100, className: num, render: (r) => cpu(r), sort: (a, b) => cpu(a) - cpu(b) },
  { key: "rss", title: "RSS", width: 120, className: num, render: (r) => formatBytes(r.procStatus?.vmRss ?? 0) },
  { key: "read", title: "Read", width: 120, className: num, render: (r) => formatBytes(r.procIo?.readBytes ?? 0) },
  { key: "write", title: "Write", width: 120, className: num, render: (r) => formatBytes(r.procIo?.writeBytes ?? 0) },
  {
    key: "spill",
    title: "Spill",
    width: 150,
    className: num,
    render: (r) => `${formatBytes(r.procSpill?.size ?? 0)} (${r.procSpill?.files ?? 0})`,
  },
  {
    key: "cmdline",
    title: "Command line",
    width: 420,
    className: "font-mono text-xs",
    render: (r) => <span title={r.cmdline}>{r.cmdline || "—"}</span>,
  },
];

export default function PidProcInfoPage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<string[]>([""]);
  const [sort, setSort] = useState<{ key: string; dir: "asc" | "desc" } | null>({ key: "cpu", dir: "desc" });

  const params = useMemo(() => {
    const hostname = searchParams.get("hostname") || undefined;
    const ssidRaw = searchParams.get("ssid") || "0";
    const ccntRaw = searchParams.get("ccnt");
    const segindexRaw = searchParams.get("segindex");
    const sliceIDRaw = searchParams.get("slice_id");
    return {
      hostname,
      ssid: Number(ssidRaw),
      ccnt: ccntRaw !== null ? Number(ccntRaw) : undefined,
      segindex: segindexRaw !== null ? Number(segindexRaw) : undefined,
      sliceId: sliceIDRaw !== null ? Number(sliceIDRaw) : undefined,
    };
  }, [searchParams]);

  const load = useCallback(() => {
    return getPidProcInfo({
      ...params,
      pageSize: PAGE_SIZE,
      pageToken: pageTokens[page - 1] ?? "",
    }).then((response) => {
      if (response.nextPageToken) {
        setPageTokens((prev) => {
          if (prev[page] === response.nextPageToken) return prev;
          const next = prev.slice(0, page);
          next[page] = response.nextPageToken;
          return next;
        });
      }
      return response;
    });
  }, [page, pageTokens, params]);

  const { data, loading, error, refresh } = useApi<PidProcInfoResponse>(load, [load]);
  const hasNext = Boolean(data?.nextPageToken);

  const rows = useMemo(() => {
    const list = [...(data?.pidProcData ?? [])];
    const col = sort && columns.find((c) => c.key === sort.key);
    if (sort && col?.sort) {
      const sign = sort.dir === "asc" ? 1 : -1;
      const cmp = col.sort;
      list.sort((a, b) => sign * cmp(a, b));
    }
    return list;
  }, [data?.pidProcData, sort]);

  const cycleSort = (key: string) =>
    setSort((s) => (s?.key !== key ? { key, dir: "desc" } : s.dir === "desc" ? { key, dir: "asc" } : null));

  const minWidth = columns.reduce((s, c) => s + c.width, 0);

  const scope = [
    ["host", params.hostname ?? "—"],
    ["ssid", String(params.ssid)],
    ...(params.ccnt !== undefined ? [["ccnt", String(params.ccnt)]] : []),
    ...(params.segindex !== undefined ? [["segindex", String(params.segindex)]] : []),
    ...(params.sliceId !== undefined ? [["slice", String(params.sliceId)]] : []),
  ] as [string, string][];

  return (
    <>
      <PageHeader
        title="Process details"
        description={
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            {scope.map(([label, value]) => (
              <span key={label}>
                {label} <span className="font-mono text-foreground">{value}</span>
              </span>
            ))}
          </span>
        }
        actions={
          <>
            <Button variant="outline" onClick={() => navigate(-1)}>
              <ArrowLeft />
              Back
            </Button>
            <Button variant="outline" onClick={refresh} disabled={loading}>
              <RefreshCw className={cn(loading && "animate-spin")} />
              Refresh
            </Button>
          </>
        }
      />
      <ErrorAlert error={error} />

      <Card className="gap-0 overflow-hidden py-0">
        <Table className="table-fixed" style={{ minWidth }}>
          <colgroup>
            {columns.map((c) => (
              <col key={c.key} style={{ width: c.width }} />
            ))}
          </colgroup>
          <TableHeader>
            <TableRow>
              {columns.map((c) => {
                const active = sort?.key === c.key ? sort.dir : null;
                const SortIcon = active === "asc" ? ArrowUp : active === "desc" ? ArrowDown : ArrowUpDown;
                const headClass = c.className?.includes("text-right") ? "text-right" : undefined;
                return (
                  <TableHead key={c.key} className={headClass}>
                    {c.sort ? (
                      <Button
                        variant="ghost"
                        size="sm"
                        className={headClass ? "-mr-2.5" : "-ml-2.5"}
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
              <TableSkeletonRows rows={8} columns={columns.length} />
            ) : rows.length === 0 ? (
              <TableEmptyRow columns={columns.length}>No processes.</TableEmptyRow>
            ) : (
              rows.map((r) => (
                <TableRow key={`${r.gpSegmentId}-${r.sessId}-${r.pid}-${r.sliceId}`} className={cn(loading && "opacity-60")}>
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
    </>
  );
}
