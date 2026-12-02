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

import { Link } from "react-router-dom";
import { Users, Zap, PauseCircle, Clock, Ban, type LucideIcon } from "lucide-react";
import { useApi } from "@/hooks/useApi";
import { getSessionStats, getSessions, type SessionStat } from "@/api/client";
import ErrorAlert from "@/components/ErrorAlert";
import PageHeader from "@/components/PageHeader";
import SessionStateBadge, { normalizeSessionState } from "@/components/SessionStateBadge";
import { TableEmptyRow, TableSkeletonRows } from "@/components/TableSkeleton";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

const stateIcon: Record<string, LucideIcon> = {
  active: Zap,
  idle: PauseCircle,
  "idle in transaction": Clock,
  "idle in transaction (aborted)": Ban,
};

function StatCard({ label, value, icon: Icon, loading }: { label: string; value: number; icon: LucideIcon; loading: boolean }) {
  return (
    <Card>
      <CardHeader>
        <CardDescription className="capitalize">{label}</CardDescription>
        <CardTitle className="text-3xl font-semibold tabular-nums">
          {loading ? <Skeleton className="h-9 w-16" /> : value.toLocaleString()}
        </CardTitle>
        <CardAction>
          <Icon className="size-4 text-muted-foreground" />
        </CardAction>
      </CardHeader>
    </Card>
  );
}

export default function DashboardPage() {
  const stats = useApi(() => getSessionStats(), []);
  const recentSessions = useApi(() => getSessions({ pageSize: 10, sort: ["TOTAL_RUNNINGTIMESECONDS:DESC"] }), []);

  const list: SessionStat[] = stats.data?.stats ?? [];
  const totalSessions = list.reduce((sum, s) => sum + (s.count ?? 0), 0);
  const sessions = recentSessions.data?.sessions ?? [];
  const statsLoading = stats.loading && !stats.data;

  return (
    <>
      <PageHeader title="Dashboard" description="Cluster-wide session overview" />
      <ErrorAlert error={stats.error} />
      <ErrorAlert error={recentSessions.error} />

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard label="Total sessions" value={totalSessions} icon={Users} loading={statsLoading} />
        {list.map((s) => {
          const normalized = normalizeSessionState(s.state ?? "");
          return (
            <StatCard
              key={s.state}
              label={normalized || s.state || "unknown"}
              value={s.count ?? 0}
              icon={stateIcon[normalized] ?? Users}
              loading={false}
            />
          );
        })}
      </div>

      <Card>
        <CardHeader>
          <CardTitle>Top sessions by running time</CardTitle>
          <CardDescription>The 10 longest-running sessions across the cluster</CardDescription>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Session ID</TableHead>
                <TableHead>User</TableHead>
                <TableHead>Database</TableHead>
                <TableHead>Host</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="text-right">Running time (s)</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {recentSessions.loading && !recentSessions.data ? (
                <TableSkeletonRows columns={6} />
              ) : sessions.length === 0 ? (
                <TableEmptyRow columns={6}>No sessions.</TableEmptyRow>
              ) : (
                sessions.map((r) => (
                  <TableRow key={`${r.sessionKey?.sessId ?? ""}-${r.sessionKey?.tmId ?? ""}`}>
                    <TableCell className="font-mono">
                      <Link to={`/session/${r.sessionKey?.sessId}`} className="font-medium underline-offset-4 hover:underline">
                        {r.sessionKey?.sessId}
                      </Link>
                    </TableCell>
                    <TableCell>{r.user}</TableCell>
                    <TableCell>{r.database}</TableCell>
                    <TableCell>{r.host}</TableCell>
                    <TableCell>
                      <SessionStateBadge state={r.state ?? ""} />
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{(r.totalRunningTimeSeconds ?? 0).toFixed(1)}</TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </>
  );
}
