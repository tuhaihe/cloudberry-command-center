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

import { Fragment, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { toast } from "sonner";
import { AlertTriangle, ArrowLeft, ArrowLeftRight, CheckCircle2, OctagonX, RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { useResourceManager } from "@/hooks/useResourceManager";
import {
  getQuery,
  getQueryRunningMetrics,
  terminateQuery,
  moveQueryToResourceGroup,
  type QueryRunningMetricsResponse,
  type RuntimeMetrics,
  type RuntimeMetricsCell,
} from "@/api/client";
import ConfirmDialog from "@/components/ConfirmDialog";
import { DescriptionItem, DescriptionList } from "@/components/DescriptionList";
import ErrorAlert from "@/components/ErrorAlert";
import { AggregatedMetricsCard, GPMetricsCard } from "@/components/MetricsDisplay";
import PageHeader from "@/components/PageHeader";
import QueryStatusBadge from "@/components/QueryStatusBadge";
import ResourceManagerNotice from "@/components/ResourceManagerNotice";
import TablePagination from "@/components/TablePagination";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

function formatBytes(value?: number | null): string {
  if (!value) return "0 B";
  if (value >= 1073741824) return `${(value / 1073741824).toFixed(2)} GB`;
  if (value >= 1048576) return `${(value / 1048576).toFixed(2)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(2)} KB`;
  return `${value} B`;
}

/** Byte formatter used by the segment metrics table (N/A for missing/zero values). */
function formatBytesOrNA(v?: number | null): string {
  if (!v) return "N/A";
  if (v > 1073741824) return `${(v / 1073741824).toFixed(2)} GB`;
  if (v > 1048576) return `${(v / 1048576).toFixed(2)} MB`;
  if (v > 1024) return `${(v / 1024).toFixed(2)} KB`;
  return `${v} B`;
}

function runtimeCPU(metrics?: RuntimeMetrics | null): number {
  return (metrics?.utime ?? 0) + (metrics?.stime ?? 0);
}

function isIdleRuntime(metrics?: RuntimeMetrics | null): boolean {
  return (metrics?.state ?? "").trim().toLowerCase() === "idle";
}

/** Heat levels for the runtime matrix, expressed as theme-token classes. */
const HEAT = {
  none: "bg-muted text-muted-foreground",
  low: "bg-secondary text-secondary-foreground",
  p25: "bg-destructive/15 text-foreground",
  p60: "bg-destructive/35 text-foreground",
  p85: "bg-destructive/60 text-foreground",
} as const;

function runtimeCellClass(metrics: RuntimeMetrics | null | undefined, maxCPU: number): string {
  if (!metrics || isIdleRuntime(metrics)) return HEAT.none;
  const cpu = runtimeCPU(metrics);
  if (cpu <= 0 || maxCPU <= 0) return HEAT.low;
  const ratio = Math.min(1, Math.max(0, cpu / maxCPU));
  if (ratio >= 0.85) return HEAT.p85;
  if (ratio >= 0.6) return HEAT.p60;
  if (ratio >= 0.25) return HEAT.p25;
  return HEAT.low;
}

const LEGEND: { label: string; className: string }[] = [
  { label: "low skew", className: HEAT.low },
  { label: "25% of slice max", className: HEAT.p25 },
  { label: "60% of slice max", className: HEAT.p60 },
  { label: "85% of slice max", className: HEAT.p85 },
  { label: "idle / no data", className: HEAT.none },
];

function RuntimeMetricsMatrix({ ssid, ccnt, reloadKey }: { ssid: number; ccnt: number; reloadKey: number }) {
  const [selectedCell, setSelectedCell] = useState<RuntimeMetricsCell | null>(null);
  const { data, loading, error } = useApi(() => getQueryRunningMetrics(ssid, ccnt), [ssid, ccnt, reloadKey]);

  const response = data as QueryRunningMetricsResponse | null;
  const cells = response?.runtimeMetrics ?? [];
  const cellMap = new Map<string, RuntimeMetricsCell>();
  for (const cell of cells) {
    cellMap.set(`${cell.sliceId}:${cell.segindex}`, cell);
  }

  const segindexes = Array.from(new Set(response?.segindex ?? [])).sort((a, b) => a - b);
  const sliceIds = Array.from(new Set(response?.sliceId ?? [])).sort((a, b) => a - b);

  const selectedMetrics = selectedCell?.runtimeMetrics ?? null;
  const maxCPUBySlice = new Map<number, number>();
  for (const cell of cells) {
    if (isIdleRuntime(cell.runtimeMetrics)) continue;
    const cpu = runtimeCPU(cell.runtimeMetrics);
    maxCPUBySlice.set(cell.sliceId, Math.max(maxCPUBySlice.get(cell.sliceId) ?? 0, cpu));
  }
  const partial = response?.dataQuality?.isPartial ?? false;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          Runtime metrics matrix
          {loading && <RefreshCw className="size-3.5 animate-spin text-muted-foreground" />}
        </CardTitle>
        <CardDescription>CPU time (utime + stime) per slice and segment, from procfs.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <ErrorAlert error={error} />
        {loading && !data ? (
          <Skeleton className="h-48 w-full" />
        ) : cells.length === 0 ? (
          <Empty className="border">
            <EmptyHeader>
              <EmptyTitle>No runtime metrics</EmptyTitle>
              <EmptyDescription>No runtime metrics from procfs yet.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className={cn("grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]", loading && "opacity-60")}>
            <div className="min-w-0 space-y-4">
              <p className="text-sm text-muted-foreground">Rows are slices; columns are segment indexes.</p>
              <div className="overflow-x-auto pb-1">
                <div
                  className="grid items-center gap-2 font-mono text-sm"
                  style={{ gridTemplateColumns: `120px repeat(${segindexes.length}, 76px)` }}
                >
                  <div />
                  {segindexes.map((segindex) => (
                    <div key={`h-${segindex}`} className="text-center text-xs text-muted-foreground">
                      {segindex}
                    </div>
                  ))}
                  {sliceIds.map((sliceId) => (
                    <Fragment key={`row-${sliceId}`}>
                      <div className="pr-2 text-right text-xs text-muted-foreground">
                        {sliceId}
                        {sliceId === 0 ? " (coord.)" : ""}
                      </div>
                      {segindexes.map((segindex) => {
                        const cell = cellMap.get(`${sliceId}:${segindex}`);
                        const active = selectedCell?.sliceId === sliceId && selectedCell?.segindex === segindex;
                        return (
                          <button
                            key={`${sliceId}-${segindex}`}
                            type="button"
                            disabled={!cell}
                            onClick={() => cell && setSelectedCell(cell)}
                            title={cell ? `slice ${sliceId}, segindex ${segindex}` : "No data"}
                            className={cn(
                              "h-14 rounded-md border font-mono text-base tabular-nums transition-shadow outline-none",
                              "focus-visible:ring-3 focus-visible:ring-ring/50 enabled:hover:ring-2 enabled:hover:ring-ring/40",
                              "disabled:cursor-not-allowed disabled:opacity-60",
                              cell ? runtimeCellClass(cell.runtimeMetrics, maxCPUBySlice.get(sliceId) ?? 0) : HEAT.none,
                              active && "ring-2 ring-primary",
                            )}
                          >
                            {cell ? runtimeCPU(cell.runtimeMetrics).toFixed(0) : "—"}
                          </button>
                        );
                      })}
                    </Fragment>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap gap-3 text-xs text-muted-foreground">
                {LEGEND.map((l) => (
                  <span key={l.label} className="flex items-center gap-1.5">
                    <span className={cn("size-3 rounded-sm border", l.className)} />
                    {l.label}
                  </span>
                ))}
              </div>
            </div>

            <div className="space-y-4 rounded-lg border bg-muted/30 p-4">
              <div className="space-y-1 text-sm">
                <p className="font-medium">
                  skew {response?.skew?.skew?.toFixed(2) ?? "0.00"} on segment {response?.skew?.segindex ?? 0}
                </p>
                <p>
                  received {response?.dataQuality?.segmentsReceived ?? 0} of {response?.dataQuality?.segmentsExpected ?? 0} hosts
                </p>
                <p className="text-muted-foreground">
                  updated {((response?.dataQuality?.freshnessMs ?? 0) / 1000).toFixed(1)} seconds ago
                </p>
              </div>

              <Alert>
                {partial ? <AlertTriangle /> : <CheckCircle2 />}
                <AlertTitle>{partial ? "Partial procfs data" : "Procfs data is complete"}</AlertTitle>
              </Alert>

              {selectedCell ? (
                <div className="space-y-3">
                  <h4 className="text-sm font-medium">
                    Cell: segindex {selectedCell.segindex}, slice {selectedCell.sliceId}
                  </h4>
                  <DescriptionList columns={2} className="gap-y-3 sm:grid-cols-2 lg:grid-cols-2">
                    <DescriptionItem label="State">{selectedMetrics?.state || "unknown"}</DescriptionItem>
                    <DescriptionItem label="CPU (utime+stime)">{runtimeCPU(selectedMetrics).toFixed(0)}</DescriptionItem>
                    <DescriptionItem label="utime">{selectedMetrics?.utime ?? 0}</DescriptionItem>
                    <DescriptionItem label="stime">{selectedMetrics?.stime ?? 0}</DescriptionItem>
                    <DescriptionItem label="RSS">{formatBytes(selectedMetrics?.vmRss)}</DescriptionItem>
                    <DescriptionItem label="VmPeak">{formatBytes(selectedMetrics?.vmPeak)}</DescriptionItem>
                    <DescriptionItem label="Read bytes">{formatBytes(selectedMetrics?.procIo?.readBytes)}</DescriptionItem>
                    <DescriptionItem label="Write bytes">{formatBytes(selectedMetrics?.procIo?.writeBytes)}</DescriptionItem>
                    <DescriptionItem label="rchar">{formatBytes(selectedMetrics?.procIo?.rchar)}</DescriptionItem>
                    <DescriptionItem label="wchar">{formatBytes(selectedMetrics?.procIo?.wchar)}</DescriptionItem>
                    <DescriptionItem label="syscr">{selectedMetrics?.procIo?.syscr ?? 0}</DescriptionItem>
                    <DescriptionItem label="syscw">{selectedMetrics?.procIo?.syscw ?? 0}</DescriptionItem>
                    <DescriptionItem label="Spill" span="full">
                      {formatBytes(selectedMetrics?.procSpill?.size)} ({selectedMetrics?.procSpill?.files ?? 0} files)
                    </DescriptionItem>
                  </DescriptionList>
                </div>
              ) : (
                <p className="text-sm text-muted-foreground">Click a matrix cell to see runtime statistics.</p>
              )}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function CodeCard({ title, text }: { title: string; text: string }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent>
        <pre className="max-h-96 overflow-auto rounded-lg bg-muted p-4 font-mono text-xs whitespace-pre">{text}</pre>
      </CardContent>
    </Card>
  );
}

const SEGMENT_COLUMNS = ["Segment", "Hostname", "Status", "Start time", "End time", "CPU (s)", "Memory", "Disk read", "Disk write", "Net sent", "Net recv"];

export default function QueryDetailPage() {
  const resourceManager = useResourceManager();
  const { usesResourceGroups } = resourceManager;
  const { ssid, ccnt } = useParams<{ ssid: string; ccnt: string }>();
  const navigate = useNavigate();
  const [confirmTerminate, setConfirmTerminate] = useState(false);
  const [moveRsgVisible, setMoveRsgVisible] = useState(false);
  const [rsgName, setRsgName] = useState("");
  const [reloadKey, setReloadKey] = useState(0);
  const [segPage, setSegPage] = useState(1);
  const [segPageSize, setSegPageSize] = useState(20);

  const { data, loading, error, refresh } = useApi(() => getQuery(Number(ssid), Number(ccnt)), [ssid, ccnt]);

  const query = data?.query;

  const reload = () => {
    refresh();
    setReloadKey((k) => k + 1);
  };

  const handleTerminate = async () => {
    setConfirmTerminate(false);
    try {
      await terminateQuery(Number(ssid), Number(ccnt));
      toast.success("Query terminated");
      reload();
    } catch (err) {
      toast.error("Failed to terminate query", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const closeMoveDialog = (open: boolean) => {
    setMoveRsgVisible(open);
    if (!open) setRsgName("");
  };

  const handleMoveRsg = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!usesResourceGroups) return;
    const name = rsgName.trim();
    if (!name) {
      toast.warning("Please enter a resource group name");
      return;
    }
    try {
      await moveQueryToResourceGroup(Number(ssid), Number(ccnt), name);
      toast.success(`Moved to resource group "${name}"`);
      closeMoveDialog(false);
      reload();
    } catch (err) {
      toast.error("Failed to move query", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const segments = query?.segmentMetrics ?? [];
  const segPaginated = segments.length > 20;
  const segRows = segPaginated ? segments.slice((segPage - 1) * segPageSize, segPage * segPageSize) : segments;
  const hasPlan = Boolean(query?.queryInfo?.planText || query?.queryInfo?.analyzeText);

  return (
    <>
      <ResourceManagerNotice mode={resourceManager.data?.resourceManager} error={resourceManager.error} />
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            <Button variant="ghost" size="icon" onClick={() => navigate("/queries")} aria-label="Back to queries">
              <ArrowLeft />
            </Button>
            <span>
              Query <span className="font-mono">{ssid}/{ccnt}</span>
            </span>
            {query && <QueryStatusBadge status={query.status ?? ""} />}
          </span>
        }
        actions={
          <>
            <Button variant="outline" onClick={reload} disabled={loading}>
              <RefreshCw className={cn(loading && "animate-spin")} />
              Refresh
            </Button>
            <Button variant="outline" disabled={!query || !usesResourceGroups} onClick={() => setMoveRsgVisible(true)}>
              <ArrowLeftRight />
              Move to RSG
            </Button>
            <Button variant="destructive" disabled={!query} onClick={() => setConfirmTerminate(true)}>
              <OctagonX />
              Terminate
            </Button>
          </>
        }
      />
      <ErrorAlert error={error} />

      {loading && !data ? (
        <div className="space-y-4">
          <Skeleton className="h-9 w-80" />
          <Skeleton className="h-64 w-full rounded-xl" />
          <Skeleton className="h-40 w-full rounded-xl" />
        </div>
      ) : (
        query && (
          <Tabs defaultValue="overview" className={cn("gap-4", loading && "opacity-60")}>
            <TabsList className="max-w-full overflow-x-auto">
              <TabsTrigger value="overview">Overview</TabsTrigger>
              <TabsTrigger value="runtime">Runtime</TabsTrigger>
              <TabsTrigger value="metrics">Metrics</TabsTrigger>
              {hasPlan && <TabsTrigger value="plan">Plan</TabsTrigger>}
              {segments.length > 0 && <TabsTrigger value="segments">Segments ({segments.length})</TabsTrigger>}
            </TabsList>

            <TabsContent value="overview" className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle>Query info</CardTitle>
                </CardHeader>
                <CardContent>
                  <DescriptionList columns={3}>
                    <DescriptionItem label="SSID">
                      <span className="font-mono">{query.queryKey?.ssid}</span>
                    </DescriptionItem>
                    <DescriptionItem label="CCNT">
                      <span className="font-mono">{query.queryKey?.ccnt}</span>
                    </DescriptionItem>
                    <DescriptionItem label="Status">
                      <QueryStatusBadge status={query.status ?? ""} />
                    </DescriptionItem>
                    <DescriptionItem label="User">{query.user}</DescriptionItem>
                    <DescriptionItem label="Database">{query.database}</DescriptionItem>
                    {usesResourceGroups && <DescriptionItem label="Resource group">{query.rsgName}</DescriptionItem>}
                    <DescriptionItem label="Host">{query.host}</DescriptionItem>
                    <DescriptionItem label="Cluster ID">{query.clusterId}</DescriptionItem>
                    <DescriptionItem label="Session ID">
                      {query.sessionKey?.sessId !== undefined && (
                        <Link to={`/session/${query.sessionKey.sessId}`} className="font-mono font-medium underline-offset-4 hover:underline">
                          {query.sessionKey.sessId}
                        </Link>
                      )}
                    </DescriptionItem>
                    <DescriptionItem label="Duration">
                      <span className="tabular-nums">{(query.queryDurationSeconds ?? 0).toFixed(1)}s</span>
                    </DescriptionItem>
                    <DescriptionItem label="Query start">{query.queryStart}</DescriptionItem>
                    <DescriptionItem label="Stat kind">{query.statKind}</DescriptionItem>
                    <DescriptionItem label="Collect time">{query.collectTime}</DescriptionItem>
                    <DescriptionItem label="Start time">{query.startTime}</DescriptionItem>
                    <DescriptionItem label="End time">{query.endTime}</DescriptionItem>
                    <DescriptionItem label="Completed">
                      <Badge variant={query.completed ? "secondary" : "outline"}>{query.completed ? "Yes" : "No"}</Badge>
                    </DescriptionItem>
                    <DescriptionItem label="Session state">{query.sessionState}</DescriptionItem>
                    <DescriptionItem label="Slices">{query.slices}</DescriptionItem>
                    <DescriptionItem label="Blocked by session">
                      {query.blockedBySessId ? (
                        <Link to={`/session/${query.blockedBySessId}`} className="font-mono font-medium underline-offset-4 hover:underline">
                          {query.blockedBySessId}
                        </Link>
                      ) : undefined}
                    </DescriptionItem>
                    <DescriptionItem label="Wait mode">{query.waitMode}</DescriptionItem>
                    <DescriptionItem label="Locked item">{query.lockedItem}</DescriptionItem>
                    <DescriptionItem label="Locked mode">{query.lockedMode}</DescriptionItem>
                    <DescriptionItem label="Message" span="full">{query.message}</DescriptionItem>
                  </DescriptionList>
                </CardContent>
              </Card>

              {query.queryInfo && (
                <Card>
                  <CardHeader>
                    <CardTitle>Query details</CardTitle>
                  </CardHeader>
                  <CardContent>
                    <DescriptionList columns={3}>
                      <DescriptionItem label="Generator">{query.queryInfo.generator}</DescriptionItem>
                      <DescriptionItem label="Query ID">
                        {query.queryInfo.queryId ? <span className="font-mono">{query.queryInfo.queryId}</span> : undefined}
                      </DescriptionItem>
                      <DescriptionItem label="Plan ID">
                        {query.queryInfo.planId ? <span className="font-mono">{query.queryInfo.planId}</span> : undefined}
                      </DescriptionItem>
                      <DescriptionItem label="User">{query.queryInfo.userName}</DescriptionItem>
                      <DescriptionItem label="Database">{query.queryInfo.databaseName}</DescriptionItem>
                      {usesResourceGroups && <DescriptionItem label="Resource group">{query.queryInfo.rsgname}</DescriptionItem>}
                      <DescriptionItem label="Submit time">{query.queryInfo.submitTime}</DescriptionItem>
                      <DescriptionItem label="Start time">{query.queryInfo.startTime}</DescriptionItem>
                      <DescriptionItem label="End time">{query.queryInfo.endTime}</DescriptionItem>
                    </DescriptionList>
                  </CardContent>
                </Card>
              )}

              <CodeCard title="Query text" text={query.queryText || "(empty)"} />
            </TabsContent>

            <TabsContent value="runtime">
              <RuntimeMetricsMatrix ssid={Number(ssid)} ccnt={Number(ccnt)} reloadKey={reloadKey} />
            </TabsContent>

            <TabsContent value="metrics" className="space-y-4">
              <GPMetricsCard title="Total query metrics" metrics={query.metrics} />
              <AggregatedMetricsCard title="Aggregated metrics" metrics={query.aggregatedMetrics} />
              {!query.metrics && !query.aggregatedMetrics && (
                <Empty className="border">
                  <EmptyHeader>
                    <EmptyTitle>No metrics</EmptyTitle>
                    <EmptyDescription>No metrics have been collected for this query.</EmptyDescription>
                  </EmptyHeader>
                </Empty>
              )}
            </TabsContent>

            {hasPlan && (
              <TabsContent value="plan" className="space-y-4">
                {query.queryInfo?.planText && <CodeCard title="Plan text" text={query.queryInfo.planText} />}
                {query.queryInfo?.analyzeText && <CodeCard title="Explain analyze" text={query.queryInfo.analyzeText} />}
              </TabsContent>
            )}

            {segments.length > 0 && (
              <TabsContent value="segments" className="space-y-4">
                <Card className="gap-0 overflow-hidden py-0">
                  <Table className="min-w-[1200px]">
                    <TableHeader>
                      <TableRow>
                        {SEGMENT_COLUMNS.map((c, i) => (
                          <TableHead key={c} className={cn(i === 0 && "sticky left-0 z-[1] bg-card", i >= 5 && "text-right")}>
                            {c}
                          </TableHead>
                        ))}
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {segRows.map((r) => (
                        <TableRow key={`${r.segmentKey?.dbid ?? 0}-${r.segmentKey?.segindex ?? 0}-${r.hostname ?? ""}`} className="group">
                          <TableCell className="sticky left-0 bg-card font-mono text-xs group-hover:bg-muted">
                            {r.segmentKey ? `dbid=${r.segmentKey.dbid} seg=${r.segmentKey.segindex}` : "N/A"}
                          </TableCell>
                          <TableCell className="max-w-[150px] truncate" title={r.hostname}>
                            {r.hostname}
                          </TableCell>
                          <TableCell>
                            <QueryStatusBadge status={r.queryStatus ?? ""} />
                          </TableCell>
                          <TableCell className="max-w-[200px] truncate">{r.startTime}</TableCell>
                          <TableCell className="max-w-[200px] truncate">{r.endTime}</TableCell>
                          <TableCell className="text-right tabular-nums">{r.metrics?.cpuUsage?.toFixed(2) ?? "N/A"}</TableCell>
                          <TableCell className="text-right tabular-nums">{formatBytesOrNA(r.metrics?.memoryUsage)}</TableCell>
                          <TableCell className="text-right tabular-nums">{formatBytesOrNA(r.metrics?.diskRead)}</TableCell>
                          <TableCell className="text-right tabular-nums">{formatBytesOrNA(r.metrics?.diskWrite)}</TableCell>
                          <TableCell className="text-right tabular-nums">{formatBytesOrNA(r.metrics?.networkSent)}</TableCell>
                          <TableCell className="text-right tabular-nums">{formatBytesOrNA(r.metrics?.networkReceived)}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </Card>
                {segPaginated && (
                  <TablePagination
                    total={segments.length}
                    totalLabel="segments"
                    page={segPage}
                    pageSize={segPageSize}
                    canNext={segPage < Math.ceil(segments.length / segPageSize)}
                    onPageChange={setSegPage}
                    onPageSizeChange={(n) => {
                      setSegPageSize(n);
                      setSegPage(1);
                    }}
                  />
                )}
              </TabsContent>
            )}
          </Tabs>
        )
      )}

      <ConfirmDialog
        open={confirmTerminate}
        onOpenChange={setConfirmTerminate}
        title="Terminate query?"
        description={`Terminate query ${ssid}/${ccnt}? This cannot be undone.`}
        confirmText="Terminate"
        destructive
        onConfirm={handleTerminate}
      />

      <Dialog open={moveRsgVisible} onOpenChange={closeMoveDialog}>
        <DialogContent>
          <form onSubmit={handleMoveRsg} className="grid gap-4">
            <DialogHeader>
              <DialogTitle>Move query to resource group</DialogTitle>
              <DialogDescription>
                Move query <span className="font-mono">{ssid}/{ccnt}</span> to another resource group.
              </DialogDescription>
            </DialogHeader>
            <FieldGroup>
              <Field>
                <FieldLabel htmlFor="rsg-name">Resource group name</FieldLabel>
                <Input
                  id="rsg-name"
                  autoFocus
                  placeholder="Resource group name"
                  value={rsgName}
                  onChange={(e) => setRsgName(e.target.value)}
                />
              </Field>
            </FieldGroup>
            <DialogFooter>
              <DialogClose asChild>
                <Button type="button" variant="outline">
                  Cancel
                </Button>
              </DialogClose>
              <Button type="submit">Move</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}
