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
import { Link, useNavigate, useParams } from "react-router-dom";
import { toast } from "sonner";
import { ArrowLeft, OctagonX, RefreshCw } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { useResourceManager } from "@/hooks/useResourceManager";
import { getSession, terminateSession, terminateQuery } from "@/api/client";
import ConfirmDialog from "@/components/ConfirmDialog";
import { DescriptionItem, DescriptionList } from "@/components/DescriptionList";
import ErrorAlert from "@/components/ErrorAlert";
import { GPMetricsCard, AggregatedMetricsCard } from "@/components/MetricsDisplay";
import PageHeader from "@/components/PageHeader";
import QueryStatusBadge from "@/components/QueryStatusBadge";
import ResourceManagerNotice from "@/components/ResourceManagerNotice";
import SessionStateBadge from "@/components/SessionStateBadge";
import { TableEmptyRow } from "@/components/TableSkeleton";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";

const codeBlock = "max-h-96 overflow-auto rounded-lg bg-muted p-4 font-mono text-xs";

export default function SessionDetailPage() {
  const resourceManager = useResourceManager();
  const { usesResourceGroups } = resourceManager;
  const { sessId } = useParams<{ sessId: string }>();
  const navigate = useNavigate();
  const [confirmSession, setConfirmSession] = useState(false);
  const [queryToKill, setQueryToKill] = useState<{ ssid: number; ccnt: number } | null>(null);

  const { data, loading, error, refresh } = useApi(() => getSession(Number(sessId)), [sessId]);

  const session = data?.session;

  const doTerminateSession = async () => {
    setConfirmSession(false);
    try {
      await terminateSession(Number(sessId));
      toast.success("Session terminated");
      navigate("/sessions");
    } catch (err) {
      toast.error("Failed to terminate session", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const doTerminateQuery = async () => {
    if (!queryToKill) return;
    const { ssid, ccnt } = queryToKill;
    setQueryToKill(null);
    try {
      await terminateQuery(ssid, ccnt);
      toast.success("Query terminated");
      refresh();
    } catch (err) {
      toast.error("Failed to terminate query", { description: err instanceof Error ? err.message : String(err) });
    }
  };

  const info = session?.runningQueryInfo;
  const queries = session?.queries ?? [];

  return (
    <>
      <ResourceManagerNotice mode={resourceManager.data?.resourceManager} error={resourceManager.error} />
      <div>
        <Button variant="ghost" size="sm" className="-ml-2.5" asChild>
          <Link to="/sessions">
            <ArrowLeft />
            Back to sessions
          </Link>
        </Button>
      </div>
      <PageHeader
        title={
          <>
            Session <span className="font-mono">{sessId}</span>
          </>
        }
        actions={
          <>
            <Button variant="outline" onClick={refresh} disabled={loading}>
              <RefreshCw className={cn(loading && "animate-spin")} />
              Refresh
            </Button>
            {session && (
              <Button variant="destructive" onClick={() => setConfirmSession(true)}>
                <OctagonX />
                Terminate session
              </Button>
            )}
          </>
        }
      />
      <ErrorAlert error={error} />

      {loading && !session && (
        <Card>
          <CardHeader>
            <Skeleton className="h-5 w-32" />
          </CardHeader>
          <CardContent className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {Array.from({ length: 12 }).map((_, i) => (
              <div key={i} className="space-y-2">
                <Skeleton className="h-3 w-20" />
                <Skeleton className="h-4 w-32" />
              </div>
            ))}
          </CardContent>
        </Card>
      )}

      {session && (
        <div className={cn("flex flex-col gap-4", loading && "opacity-60")}>
          <Card>
            <CardHeader>
              <CardTitle>Session info</CardTitle>
            </CardHeader>
            <CardContent>
              <DescriptionList columns={3}>
                <DescriptionItem label="Session ID">
                  <span className="font-mono">{session.sessionKey?.sessId}</span>
                </DescriptionItem>
                <DescriptionItem label="TM ID">
                  <span className="font-mono">{session.sessionKey?.tmId}</span>
                </DescriptionItem>
                <DescriptionItem label="PID">
                  <span className="font-mono">{session.pid}</span>
                </DescriptionItem>
                <DescriptionItem label="State">
                  <SessionStateBadge state={session.state ?? ""} />
                </DescriptionItem>
                <DescriptionItem label="User">{session.user}</DescriptionItem>
                <DescriptionItem label="Database">{session.database}</DescriptionItem>
                <DescriptionItem label="Host">{session.host}</DescriptionItem>
                <DescriptionItem label="Cluster ID">{session.clusterId}</DescriptionItem>
                <DescriptionItem label="Collect time">{session.collectTime}</DescriptionItem>
                <DescriptionItem label="Application">{session.applicationName}</DescriptionItem>
                <DescriptionItem label="Client address">{session.clientAddr}</DescriptionItem>
                <DescriptionItem label="Client hostname">{session.clientHostname}</DescriptionItem>
                <DescriptionItem label="Client port">{session.clientPort}</DescriptionItem>
                {usesResourceGroups && <DescriptionItem label="Resource group">{session.rsgName}</DescriptionItem>}
                {usesResourceGroups && <DescriptionItem label="Resource group ID">{session.rsgId || ""}</DescriptionItem>}
                {usesResourceGroups && <DescriptionItem label="RSG queue duration">{session.rsgQueueDuration}</DescriptionItem>}
                <DescriptionItem label="Wait event type">{session.waitEventType}</DescriptionItem>
                <DescriptionItem label="Wait event">{session.waitEvent}</DescriptionItem>
                <DescriptionItem label="Waiting">{session.waiting ? "Yes" : "No"}</DescriptionItem>
                <DescriptionItem label="Waiting reason">{session.waitingReason}</DescriptionItem>
                <DescriptionItem label="Running time">
                  <span className="tabular-nums">{(session.totalRunningTimeSeconds ?? 0).toFixed(1)}s</span>
                </DescriptionItem>
                <DescriptionItem label="Backend start">{session.backendStart}</DescriptionItem>
                <DescriptionItem label="Transaction start">{session.xactStart}</DescriptionItem>
                <DescriptionItem label="Query start">{session.queryStart}</DescriptionItem>
                <DescriptionItem label="State change">{session.stateChange}</DescriptionItem>
                <DescriptionItem label="Backend XID">
                  {session.backendXid ? <span className="font-mono">{session.backendXid}</span> : ""}
                </DescriptionItem>
                <DescriptionItem label="Backend XMIN">
                  {session.backendXmin ? <span className="font-mono">{session.backendXmin}</span> : ""}
                </DescriptionItem>
                <DescriptionItem label="Blocked by session">
                  {session.blockedBySessId ? (
                    <Link to={`/session/${session.blockedBySessId}`} className="font-mono font-medium underline-offset-4 hover:underline">
                      {session.blockedBySessId}
                    </Link>
                  ) : (
                    ""
                  )}
                </DescriptionItem>
                <DescriptionItem label="Wait mode">{session.waitMode}</DescriptionItem>
                <DescriptionItem label="Locked item">{session.lockedItem}</DescriptionItem>
                <DescriptionItem label="Locked mode">{session.lockedMode}</DescriptionItem>
                <DescriptionItem label="Running query status">{session.runningQueryStatus}</DescriptionItem>
                <DescriptionItem label="Running query level">{session.runningQueryLevel}</DescriptionItem>
                <DescriptionItem label="Running query slices">{session.runningQuerySlices}</DescriptionItem>
                <DescriptionItem label="Running query error">{session.runningQueryError}</DescriptionItem>
                <DescriptionItem label="Blocked session level">{session.blockedSessionLevel || ""}</DescriptionItem>
              </DescriptionList>
            </CardContent>
          </Card>

          {session.runningQueryText && (
            <Card>
              <CardHeader>
                <CardTitle>Running query text</CardTitle>
              </CardHeader>
              <CardContent>
                <pre className={codeBlock}>{session.runningQueryText}</pre>
              </CardContent>
            </Card>
          )}

          {info && (
            <Card>
              <CardHeader>
                <CardTitle>Running query details</CardTitle>
              </CardHeader>
              <CardContent className="flex flex-col gap-6">
                <DescriptionList columns={3}>
                  <DescriptionItem label="Generator">{info.generator}</DescriptionItem>
                  <DescriptionItem label="Query ID">
                    {info.queryId ? <span className="font-mono">{info.queryId}</span> : ""}
                  </DescriptionItem>
                  <DescriptionItem label="Plan ID">
                    {info.planId ? <span className="font-mono">{info.planId}</span> : ""}
                  </DescriptionItem>
                  <DescriptionItem label="User">{info.userName}</DescriptionItem>
                  <DescriptionItem label="Database">{info.databaseName}</DescriptionItem>
                  {usesResourceGroups && <DescriptionItem label="Resource group">{info.rsgname}</DescriptionItem>}
                  <DescriptionItem label="Submit time">{info.submitTime}</DescriptionItem>
                  <DescriptionItem label="Start time">{info.startTime}</DescriptionItem>
                  <DescriptionItem label="End time">{info.endTime}</DescriptionItem>
                </DescriptionList>
                {info.planText && (
                  <div className="space-y-2">
                    <h3 className="text-sm font-medium">Plan text</h3>
                    <pre className={codeBlock}>{info.planText}</pre>
                  </div>
                )}
                {info.analyzeText && (
                  <div className="space-y-2">
                    <h3 className="text-sm font-medium">Explain analyze</h3>
                    <pre className={codeBlock}>{info.analyzeText}</pre>
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          <GPMetricsCard title="Query Metrics (Current Query)" metrics={session.queryMetrics} />
          <GPMetricsCard title="Total Metrics (Session Lifetime)" metrics={session.totalMetrics} />
          <GPMetricsCard title="Last Metrics (1h Window)" metrics={session.lastMetrics} />
          <AggregatedMetricsCard title="Aggregated Metrics" metrics={session.aggregatedMetrics} />

          <Card className="gap-0 overflow-hidden py-0">
            <CardHeader className="border-b py-4">
              <CardTitle>Queries</CardTitle>
              <CardAction>
                <span className="text-sm text-muted-foreground tabular-nums">{queries.length}</span>
              </CardAction>
            </CardHeader>
            <Table className="table-fixed" style={{ minWidth: 900 }}>
              <colgroup>
                <col style={{ width: 130 }} />
                <col />
                <col style={{ width: 120 }} />
                <col style={{ width: 120 }} />
                <col style={{ width: 190 }} />
                <col style={{ width: 100 }} />
              </colgroup>
              <TableHeader>
                <TableRow>
                  <TableHead>SSID/CCNT</TableHead>
                  <TableHead>Query text</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="text-right">Duration (s)</TableHead>
                  <TableHead>Query start</TableHead>
                  <TableHead />
                </TableRow>
              </TableHeader>
              <TableBody>
                {queries.length === 0 ? (
                  <TableEmptyRow columns={6}>No queries.</TableEmptyRow>
                ) : (
                  queries.map((r) => {
                    const ssid = r.queryKey?.ssid ?? 0;
                    const ccnt = r.queryKey?.ccnt ?? 0;
                    return (
                      <TableRow key={`${ssid}-${ccnt}`}>
                        <TableCell className="font-mono">
                          <Link to={`/query/${ssid}/${ccnt}`} className="font-medium underline-offset-4 hover:underline">
                            {r.queryKey?.ssid}/{r.queryKey?.ccnt}
                          </Link>
                        </TableCell>
                        <TableCell className="truncate font-mono text-xs" title={r.queryText}>
                          {r.queryText || "—"}
                        </TableCell>
                        <TableCell>
                          <QueryStatusBadge status={r.status ?? ""} />
                        </TableCell>
                        <TableCell className="text-right tabular-nums">{(r.queryDurationSeconds ?? 0).toFixed(1)}</TableCell>
                        <TableCell className="truncate">{r.queryStart || "—"}</TableCell>
                        <TableCell>
                          <Button variant="destructive" size="sm" onClick={() => setQueryToKill({ ssid, ccnt })}>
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
        </div>
      )}

      <ConfirmDialog
        open={confirmSession}
        onOpenChange={setConfirmSession}
        title="Terminate session?"
        description={`Session ${sessId} will be terminated. This cannot be undone.`}
        confirmText="Terminate"
        destructive
        onConfirm={doTerminateSession}
      />
      <ConfirmDialog
        open={queryToKill !== null}
        onOpenChange={(o) => !o && setQueryToKill(null)}
        title="Terminate query?"
        description={`Query ${queryToKill?.ssid}/${queryToKill?.ccnt} will be cancelled. This cannot be undone.`}
        confirmText="Terminate"
        destructive
        onConfirm={doTerminateQuery}
      />
    </>
  );
}
