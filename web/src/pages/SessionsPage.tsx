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

import { useState, useCallback, useEffect, useMemo, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { ArrowDown, ArrowUp, OctagonX, RefreshCw, Trash2, TriangleAlert } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { useResourceManager } from "@/hooks/useResourceManager";
import {
  getSessions,
  terminateSession,
  terminateSessions,
  type SessionInfo,
  type GetSessionsParams,
} from "@/api/client";
import ConfirmDialog from "@/components/ConfirmDialog";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import ResourceManagerNotice from "@/components/ResourceManagerNotice";
import SearchInput from "@/components/SearchInput";
import SessionStateBadge from "@/components/SessionStateBadge";
import TablePagination from "@/components/TablePagination";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";

type Col = { key: string; title: string; width: number; className?: string; render: (r: SessionInfo) => React.ReactNode };

const text = (v: unknown) => (v === undefined || v === null || v === "" ? "—" : String(v));

const SORT_FIELD = "TOTAL_RUNNINGTIMESECONDS";
const ALL_STATES = "all";

const STATE_OPTIONS = [
  { value: "SESSION_STATUS_ACTIVE", label: "Active" },
  { value: "SESSION_STATUS_IDLE", label: "Idle" },
  { value: "SESSION_STATUS_IDLE_IN_TRANSACTION", label: "Idle in Transaction" },
  { value: "SESSION_STATUS_IDLE_IN_TRANSACTION_ABORTED", label: "Idle in Txn (Aborted)" },
];

function buildColumns(usesResourceGroups: boolean): Col[] {
  return [
    { key: "pid", title: "PID", width: 80, className: "tabular-nums", render: (r) => text(r.pid) },
    { key: "user", title: "User", width: 120, render: (r) => text(r.user) },
    { key: "database", title: "Database", width: 120, render: (r) => text(r.database) },
    { key: "host", title: "Host", width: 140, render: (r) => text(r.host) },
    { key: "applicationName", title: "App", width: 140, render: (r) => text(r.applicationName) },
    { key: "state", title: "State", width: 150, render: (r) => <SessionStateBadge state={r.state ?? ""} /> },
    {
      key: "totalRunningTimeSeconds",
      title: "Running (s)",
      width: 130,
      className: "text-right tabular-nums",
      render: (r) => (r.totalRunningTimeSeconds ?? 0).toFixed(1),
    },
    { key: "clientAddr", title: "Client addr", width: 130, render: (r) => text(r.clientAddr) },
    { key: "clientHostname", title: "Client host", width: 140, render: (r) => text(r.clientHostname) },
    { key: "clientPort", title: "Client port", width: 100, className: "tabular-nums", render: (r) => text(r.clientPort) },
    { key: "waitEventType", title: "Wait event type", width: 140, render: (r) => text(r.waitEventType) },
    { key: "waitEvent", title: "Wait event", width: 140, render: (r) => text(r.waitEvent) },
    { key: "waiting", title: "Waiting", width: 80, render: (r) => (r.waiting ? "Yes" : "No") },
    { key: "waitingReason", title: "Waiting reason", width: 140, render: (r) => text(r.waitingReason) },
    ...(usesResourceGroups
      ? [
          { key: "rsgName", title: "RSG name", width: 130, render: (r: SessionInfo) => text(r.rsgName) },
          { key: "rsgQueueDuration", title: "RSG queue duration", width: 150, render: (r: SessionInfo) => text(r.rsgQueueDuration) },
        ]
      : []),
    { key: "backendStart", title: "Backend start", width: 190, render: (r) => text(r.backendStart) },
    { key: "xactStart", title: "Xact start", width: 190, render: (r) => text(r.xactStart) },
    { key: "queryStart", title: "Query start", width: 190, render: (r) => text(r.queryStart) },
    { key: "stateChange", title: "State change", width: 190, render: (r) => text(r.stateChange) },
    { key: "backendXid", title: "Backend XID", width: 120, className: "font-mono text-xs", render: (r) => text(r.backendXid) },
    { key: "backendXmin", title: "Backend XMIN", width: 120, className: "font-mono text-xs", render: (r) => text(r.backendXmin) },
    {
      key: "blockedBySessId",
      title: "Blocked by",
      width: 110,
      render: (r) =>
        r.blockedBySessId ? (
          <Link to={`/session/${r.blockedBySessId}`} className="font-mono underline-offset-4 hover:underline">
            {r.blockedBySessId}
          </Link>
        ) : (
          text(null)
        ),
    },
    { key: "waitMode", title: "Wait mode", width: 120, render: (r) => text(r.waitMode) },
    { key: "lockedItem", title: "Locked item", width: 140, render: (r) => text(r.lockedItem) },
    { key: "lockedMode", title: "Locked mode", width: 120, render: (r) => text(r.lockedMode) },
    {
      key: "runningQueryText",
      title: "Running query",
      width: 240,
      className: "font-mono text-xs",
      render: (r) => <span title={r.runningQueryText}>{text(r.runningQueryText)}</span>,
    },
    { key: "runningQueryStatus", title: "Query status", width: 120, render: (r) => text(r.runningQueryStatus) },
    { key: "runningQueryLevel", title: "Query level", width: 100, render: (r) => text(r.runningQueryLevel) },
    { key: "runningQuerySlices", title: "Query slices", width: 110, render: (r) => text(r.runningQuerySlices) },
    { key: "runningQueryError", title: "Query error", width: 160, render: (r) => text(r.runningQueryError) },
    { key: "blockedSessionLevel", title: "Blocked level", width: 120, render: (r) => text(r.blockedSessionLevel || null) },
    { key: "queries", title: "Queries", width: 80, className: "text-right tabular-nums", render: (r) => r.queries?.length ?? 0 },
    { key: "tmId", title: "TM ID", width: 110, className: "font-mono text-xs", render: (r) => text(r.sessionKey?.tmId) },
  ];
}

type BulkTarget = { database: string; username: string; queryId: number };

export default function SessionsPage() {
  const resourceManager = useResourceManager();
  const { usesResourceGroups } = resourceManager;
  const [params, setParams] = useState<GetSessionsParams>({
    pageSize: 50,
    showSystem: false,
    sort: [`${SORT_FIELD}:DESC`],
  });
  const [filterUser, setFilterUser] = useState("");
  const [filterDatabase, setFilterDatabase] = useState("");
  const [filterState, setFilterState] = useState("");
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<Record<number, string>>({ 1: "" });

  // Single-session kill confirmation
  const [toKill, setToKill] = useState<string | null>(null);

  // Bulk terminate dialog state
  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkDatabase, setBulkDatabase] = useState("");
  const [bulkUsername, setBulkUsername] = useState("");
  const [bulkQueryId, setBulkQueryId] = useState("");
  const [bulkConfirm, setBulkConfirm] = useState<BulkTarget | null>(null);
  const [terminateLoading, setTerminateLoading] = useState(false);

  const resetPagination = useCallback(() => {
    setPage(1);
    setPageTokens({ 1: "" });
  }, []);

  const buildParams = useCallback((): GetSessionsParams => {
    const filters: Record<string, string> = {};
    if (filterUser) filters["filter_user"] = filterUser;
    if (filterDatabase) filters["filter_database"] = filterDatabase;
    if (filterState) filters["filter_state"] = filterState;
    return { ...params, pageToken: pageTokens[page] ?? "", filters };
  }, [params, filterUser, filterDatabase, filterState, page, pageTokens]);

  const { data, loading, error, refresh } = useApi(
    () => getSessions(buildParams()),
    [params, filterUser, filterDatabase, filterState, page, pageTokens],
  );

  useEffect(() => {
    const nextToken = data?.nextPageToken;
    if (!nextToken) return;
    setPageTokens((prev) => (prev[page + 1] === nextToken ? prev : { ...prev, [page + 1]: nextToken }));
  }, [data?.nextPageToken, page]);

  const columns = useMemo(() => buildColumns(usesResourceGroups), [usesResourceGroups]);
  const rows = data?.sessions ?? [];
  const pageSize = params.pageSize ?? 50;
  const total = Number(data?.totalCount ?? 0);
  const colCount = columns.length + 2;
  const minWidth = 110 + 100 + columns.reduce((s, c) => s + c.width, 0);
  const sortDesc = (params.sort?.[0] ?? `${SORT_FIELD}:DESC`).endsWith(":DESC");

  const toggleSort = () => {
    setParams((p) => ({ ...p, sort: [`${SORT_FIELD}:${sortDesc ? "ASC" : "DESC"}`] }));
    resetPagination();
  };

  const confirmKill = async () => {
    if (!toKill) return;
    const sessId = toKill;
    setToKill(null);
    try {
      await terminateSession(Number(sessId));
      toast.success(`Session ${sessId} terminated`);
      refresh();
    } catch (err) {
      toast.error("Failed to terminate session", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const resetBulkForm = () => {
    setBulkDatabase("");
    setBulkUsername("");
    setBulkQueryId("");
  };

  const submitBulk = (e: FormEvent) => {
    e.preventDefault();
    const database = bulkDatabase.trim();
    const username = bulkUsername.trim();
    const parsed = Number(bulkQueryId.trim());
    const queryId = Number.isFinite(parsed) && parsed > 0 ? Math.floor(parsed) : 0;
    if (!database && !username && !queryId) {
      toast.warning("Please specify at least one filter (database, username, or query ID)");
      return;
    }
    setBulkConfirm({ database, username, queryId });
  };

  const confirmBulk = async () => {
    if (!bulkConfirm) return;
    const target = bulkConfirm;
    setBulkConfirm(null);
    setTerminateLoading(true);
    try {
      const resp = await terminateSessions(target);
      const results = resp.terminateResponse ?? [];
      const successCount = results.filter((r) => r.statusCode === "TERMINATE_RESPONSE_STATUS_CODE_SUCCESS").length;
      const errorCount = results.length - successCount;
      if (errorCount === 0) {
        toast.success(`Successfully terminated ${successCount} session(s)`);
      } else {
        toast.warning(`Terminated ${successCount} session(s), ${errorCount} failed`);
      }
      setBulkOpen(false);
      resetBulkForm();
      refresh();
    } catch (err) {
      toast.error("Failed to terminate sessions", { description: err instanceof Error ? err.message : String(err) });
    } finally {
      setTerminateLoading(false);
    }
  };

  const SortIcon = sortDesc ? ArrowDown : ArrowUp;
  const sticky = "sticky z-[1] bg-card";

  return (
    <>
      <ResourceManagerNotice mode={resourceManager.data?.resourceManager} error={resourceManager.error} />
      <PageHeader
        title="Sessions"
        description="Backend sessions across the cluster"
        actions={
          <>
            <Button variant="outline" onClick={refresh} disabled={loading}>
              <RefreshCw className={cn(loading && "animate-spin")} />
              Refresh
            </Button>
            <Button variant="destructive" onClick={() => setBulkOpen(true)}>
              <Trash2 />
              Terminate sessions
            </Button>
          </>
        }
      />
      <ErrorAlert error={error} />

      <div className="flex flex-wrap items-center gap-2">
        <SearchInput placeholder="Filter by user…" onSearch={(v) => { setFilterUser(v); resetPagination(); }} />
        <SearchInput placeholder="Filter by database…" onSearch={(v) => { setFilterDatabase(v); resetPagination(); }} />
        <Select
          value={filterState || ALL_STATES}
          onValueChange={(v) => {
            setFilterState(v === ALL_STATES ? "" : v);
            resetPagination();
          }}
        >
          <SelectTrigger className="w-full sm:w-52" aria-label="Filter by state">
            <SelectValue placeholder="Filter by state" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL_STATES}>All states</SelectItem>
            {STATE_OPTIONS.map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <div className="flex items-center gap-2 px-1">
          <Switch
            id="show-system"
            checked={params.showSystem ?? false}
            onCheckedChange={(v) => {
              setParams((p) => ({ ...p, showSystem: v }));
              resetPagination();
            }}
          />
          <Label htmlFor="show-system">Show system sessions</Label>
        </div>
      </div>

      <Card className="gap-0 overflow-hidden py-0">
        <Table className="table-fixed" style={{ minWidth }}>
          <colgroup>
            <col style={{ width: 110 }} />
            {columns.map((c) => <col key={c.key} style={{ width: c.width }} />)}
            <col style={{ width: 100 }} />
          </colgroup>
          <TableHeader>
            <TableRow>
              <TableHead className={cn(sticky, "left-0")}>Session ID</TableHead>
              {columns.map((c) => (
                <TableHead key={c.key} className={c.className?.replace("font-mono text-xs", "")}>
                  {c.key === "totalRunningTimeSeconds" ? (
                    <Button variant="ghost" size="sm" className="-mr-2.5" onClick={toggleSort}>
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
              <TableEmptyRow columns={colCount}>No sessions.</TableEmptyRow>
            ) : (
              rows.map((r) => {
                const sessId = r.sessionKey?.sessId ?? "";
                return (
                  <TableRow key={`${sessId}-${r.sessionKey?.tmId ?? ""}`} className={cn("group", loading && "opacity-60")}>
                    <TableCell className={cn(sticky, "left-0 font-mono group-hover:bg-muted")}>
                      <Link to={`/session/${sessId}`} className="font-medium underline-offset-4 hover:underline">
                        {sessId}
                      </Link>
                    </TableCell>
                    {columns.map((c) => (
                      <TableCell key={c.key} className={cn("truncate", c.className)}>
                        {c.render(r)}
                      </TableCell>
                    ))}
                    <TableCell className={cn(sticky, "right-0 group-hover:bg-muted")}>
                      <Button variant="destructive" size="sm" onClick={() => setToKill(sessId || "0")}>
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
        totalLabel="sessions"
        page={page}
        pageSize={pageSize}
        canNext={pageTokens[page + 1] !== undefined && page < Math.ceil(total / pageSize)}
        onPageChange={setPage}
        onPageSizeChange={(n) => {
          setParams((p) => ({ ...p, pageSize: n }));
          resetPagination();
        }}
      />

      <ConfirmDialog
        open={toKill !== null}
        onOpenChange={(o) => !o && setToKill(null)}
        title="Terminate session?"
        description={`Session ${toKill} will be terminated. This cannot be undone.`}
        confirmText="Terminate"
        destructive
        onConfirm={confirmKill}
      />

      <Dialog
        open={bulkOpen}
        onOpenChange={(o) => {
          setBulkOpen(o);
          if (!o) resetBulkForm();
        }}
      >
        <DialogContent className="sm:max-w-md">
          <form onSubmit={submitBulk} className="grid gap-4">
            <DialogHeader>
              <DialogTitle>Terminate multiple sessions</DialogTitle>
              <DialogDescription>Terminate every session that matches all of the filters below.</DialogDescription>
            </DialogHeader>
            <Alert>
              <TriangleAlert />
              <AlertTitle>This will terminate all matching sessions.</AlertTitle>
              <AlertDescription>
                At least one filter must be provided. Leave a field empty to not filter by it.
              </AlertDescription>
            </Alert>
            <FieldGroup>
              <Field>
                <FieldLabel htmlFor="bulk-database">Database</FieldLabel>
                <Input id="bulk-database" placeholder="e.g. mydb" value={bulkDatabase} onChange={(e) => setBulkDatabase(e.target.value)} />
                <FieldDescription>Terminate sessions connected to this database.</FieldDescription>
              </Field>
              <Field>
                <FieldLabel htmlFor="bulk-username">Username</FieldLabel>
                <Input id="bulk-username" placeholder="e.g. gpadmin" value={bulkUsername} onChange={(e) => setBulkUsername(e.target.value)} />
                <FieldDescription>Terminate sessions belonging to this user.</FieldDescription>
              </Field>
              <Field>
                <FieldLabel htmlFor="bulk-query-id">Query ID</FieldLabel>
                <Input
                  id="bulk-query-id"
                  type="number"
                  inputMode="numeric"
                  min={0}
                  placeholder="e.g. 12345"
                  className="font-mono"
                  value={bulkQueryId}
                  onChange={(e) => setBulkQueryId(e.target.value)}
                />
                <FieldDescription>Terminate sessions running this normalized query ID.</FieldDescription>
              </Field>
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => { setBulkOpen(false); resetBulkForm(); }}>
                Cancel
              </Button>
              <Button type="submit" variant="destructive" disabled={terminateLoading}>
                {terminateLoading ? <Spinner /> : <Trash2 />}
                Terminate
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={bulkConfirm !== null}
        onOpenChange={(o) => !o && setBulkConfirm(null)}
        title="Confirm bulk terminate"
        description={
          <span className="grid gap-2">
            <span>This will terminate all sessions matching:</span>
            <span className="grid gap-1 pl-4">
              {bulkConfirm?.database && (
                <span>
                  <span className="font-medium text-foreground">Database:</span> <span className="font-mono">{bulkConfirm.database}</span>
                </span>
              )}
              {bulkConfirm?.username && (
                <span>
                  <span className="font-medium text-foreground">Username:</span> <span className="font-mono">{bulkConfirm.username}</span>
                </span>
              )}
              {bulkConfirm !== null && bulkConfirm.queryId > 0 && (
                <span>
                  <span className="font-medium text-foreground">Query ID:</span> <span className="font-mono">{bulkConfirm.queryId}</span>
                </span>
              )}
            </span>
            <span className="font-medium text-destructive">This action cannot be undone.</span>
          </span>
        }
        confirmText="Terminate all matching"
        destructive
        onConfirm={confirmBulk}
      />
    </>
  );
}
