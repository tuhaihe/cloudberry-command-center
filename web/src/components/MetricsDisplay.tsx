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

import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import type { GPMetrics, AggregatedMetrics } from "@/api/client";
import { DescriptionItem, DescriptionList } from "@/components/DescriptionList";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Separator } from "@/components/ui/separator";

/** Format a number: if it looks like a float show 2 decimals, otherwise show as-is. */
function fmt(v: number | undefined | null): string {
  if (v === undefined || v === null) return "N/A";
  if (Number.isInteger(v)) return v.toLocaleString();
  return v.toFixed(2);
}

function fmtBytes(v: number | undefined | null): string {
  if (v === undefined || v === null) return "N/A";
  if (v === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(v) / Math.log(1024)), units.length - 1);
  return `${(v / Math.pow(1024, i)).toFixed(2)} ${units[i]}`;
}

/** A metric value rendered with tabular figures. */
function M({ label, children }: { label: string; children: ReactNode }) {
  return (
    <DescriptionItem label={label}>
      <span className="font-mono tabular-nums">{children}</span>
    </DescriptionItem>
  );
}

function SubHeading({ children }: { children: ReactNode }) {
  return <h4 className="text-sm font-medium">{children}</h4>;
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Collapsible className="rounded-lg border">
      <CollapsibleTrigger asChild>
        <Button variant="ghost" className="group w-full justify-between px-3">
          {title}
          <ChevronDown className="transition-transform group-data-[state=open]:rotate-180" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="space-y-4 border-t p-4">{children}</CollapsibleContent>
    </Collapsible>
  );
}

export function GPMetricsCard({
  title,
  metrics,
}: {
  title: string;
  metrics: GPMetrics | null | undefined;
}) {
  if (!metrics) return null;
  const s = metrics.systemStat;
  const ins = metrics.instrumentation;
  const sp = metrics.spill;

  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <DescriptionList columns={3}>
          <M label="CPU usage (s)">{fmt(metrics.cpuUsage)}</M>
          <M label="Memory (RSS)">{fmtBytes(metrics.memoryUsage)}</M>
          <M label="Disk read">{fmtBytes(metrics.diskRead)}</M>
          <M label="Disk write">{fmtBytes(metrics.diskWrite)}</M>
          <M label="Network sent">{fmtBytes(metrics.networkSent)}</M>
          <M label="Network received">{fmtBytes(metrics.networkReceived)}</M>
        </DescriptionList>

        {(s || ins || sp) && (
          <div className="space-y-2">
            {s && (
              <Section title="System statistics (procfs)">
                <DescriptionList columns={3}>
                  <M label="Running time (s)">{fmt(s.runningTimeSeconds)}</M>
                  <M label="User time (s)">{fmt(s.userTimeSeconds)}</M>
                  <M label="Kernel time (s)">{fmt(s.kernelTimeSeconds)}</M>
                  <M label="Virtual memory">{fmtBytes(s.vsize)}</M>
                  <M label="RSS">{fmtBytes(s.rss)}</M>
                  <M label="VM peak (KB)">{fmt(s.vmPeakKb)}</M>
                  <M label="Read chars">{fmtBytes(s.rchar)}</M>
                  <M label="Write chars">{fmtBytes(s.wchar)}</M>
                  <M label="Read syscalls">{fmt(s.syscr)}</M>
                  <M label="Write syscalls">{fmt(s.syscw)}</M>
                  <M label="Read bytes (disk)">{fmtBytes(s.readBytes)}</M>
                  <M label="Write bytes (disk)">{fmtBytes(s.writeBytes)}</M>
                  <M label="Cancelled write bytes">{fmtBytes(s.cancelledWriteBytes)}</M>
                </DescriptionList>
              </Section>
            )}

            {ins && (
              <Section title="Instrumentation (plan nodes)">
                <DescriptionList columns={3}>
                  <M label="Tuples">{fmt(ins.ntuples)}</M>
                  <M label="Loops">{fmt(ins.nloops)}</M>
                  <M label="Tuple count">{fmt(ins.tuplecount)}</M>
                  <M label="First tuple (s)">{fmt(ins.firsttuple)}</M>
                  <M label="Startup (s)">{fmt(ins.startup)}</M>
                  <M label="Total (s)">{fmt(ins.total)}</M>
                  <M label="Startup time (s)">{fmt(ins.startupTime)}</M>
                  <M label="Inherited calls">{fmt(ins.inheritedCalls)}</M>
                  <M label="Inherited time (s)">{fmt(ins.inheritedTime)}</M>
                </DescriptionList>

                <Separator />
                <SubHeading>Block I/O</SubHeading>
                <DescriptionList columns={3}>
                  <M label="Shared blks hit">{fmt(ins.sharedBlksHit)}</M>
                  <M label="Shared blks read">{fmt(ins.sharedBlksRead)}</M>
                  <M label="Shared blks dirtied">{fmt(ins.sharedBlksDirtied)}</M>
                  <M label="Shared blks written">{fmt(ins.sharedBlksWritten)}</M>
                  <M label="Local blks hit">{fmt(ins.localBlksHit)}</M>
                  <M label="Local blks read">{fmt(ins.localBlksRead)}</M>
                  <M label="Local blks dirtied">{fmt(ins.localBlksDirtied)}</M>
                  <M label="Local blks written">{fmt(ins.localBlksWritten)}</M>
                  <M label="Temp blks read">{fmt(ins.tempBlksRead)}</M>
                  <M label="Temp blks written">{fmt(ins.tempBlksWritten)}</M>
                  <M label="Blk read time (s)">{fmt(ins.blkReadTime)}</M>
                  <M label="Blk write time (s)">{fmt(ins.blkWriteTime)}</M>
                </DescriptionList>

                {(ins.sent || ins.received) && (
                  <>
                    <Separator />
                    <SubHeading>Network</SubHeading>
                    <DescriptionList columns={3}>
                      {ins.sent && (
                        <>
                          <M label="Sent total bytes">{fmtBytes(ins.sent.totalBytes)}</M>
                          <M label="Sent tuple bytes">{fmtBytes(ins.sent.tupleBytes)}</M>
                          <M label="Sent chunks">{fmt(ins.sent.chunks)}</M>
                        </>
                      )}
                      {ins.received && (
                        <>
                          <M label="Recv total bytes">{fmtBytes(ins.received.totalBytes)}</M>
                          <M label="Recv tuple bytes">{fmtBytes(ins.received.tupleBytes)}</M>
                          <M label="Recv chunks">{fmt(ins.received.chunks)}</M>
                        </>
                      )}
                    </DescriptionList>
                  </>
                )}

                {ins.interconnect && (
                  <>
                    <Separator />
                    <SubHeading>Interconnect</SubHeading>
                    <DescriptionList columns={3}>
                      <M label="Active connections">{fmt(ins.interconnect.activeConnectionsNum)}</M>
                      <M label="Retransmits">{fmt(ins.interconnect.retransmits)}</M>
                      <M label="Send packets">{fmt(ins.interconnect.sndPktNum)}</M>
                      <M label="Recv packets">{fmt(ins.interconnect.recvPktNum)}</M>
                      <M label="Disordered packets">{fmt(ins.interconnect.disorderedPktNum)}</M>
                      <M label="Duplicated packets">{fmt(ins.interconnect.duplicatedPktNum)}</M>
                      <M label="CRC errors">{fmt(ins.interconnect.crcErrors)}</M>
                      <M label="Mismatch count">{fmt(ins.interconnect.mismatchNum)}</M>
                      <M label="Recv ack count">{fmt(ins.interconnect.recvAckNum)}</M>
                      <M label="Status query msgs">{fmt(ins.interconnect.statusQueryMsgNum)}</M>
                      <M label="Startup cached pkts">{fmt(ins.interconnect.startupCachedPktNum)}</M>
                      <M label="Total recv queue size">{fmt(ins.interconnect.totalRecvQueueSize)}</M>
                      <M label="Recv queue counting time">{fmt(ins.interconnect.recvQueueSizeCountingTime)}</M>
                      <M label="Total capacity">{fmt(ins.interconnect.totalCapacity)}</M>
                      <M label="Capacity counting time">{fmt(ins.interconnect.capacityCountingTime)}</M>
                      <M label="Total buffers">{fmt(ins.interconnect.totalBuffers)}</M>
                      <M label="Buffer counting time">{fmt(ins.interconnect.bufferCountingTime)}</M>
                    </DescriptionList>
                  </>
                )}
              </Section>
            )}

            {sp && (
              <Section title="Spill files">
                <DescriptionList columns={2}>
                  <M label="File count">{fmt(sp.fileCount)}</M>
                  <M label="Total bytes">{fmtBytes(sp.totalBytes)}</M>
                </DescriptionList>
              </Section>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export function AggregatedMetricsCard({
  title,
  metrics,
}: {
  title: string;
  metrics: AggregatedMetrics | null | undefined;
}) {
  if (!metrics) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent>
        <DescriptionList columns={3}>
          <M label="Calls">{fmt(metrics.calls)}</M>
          <M label="Total time (s)">{fmt(metrics.totalTime)}</M>
          <M label="Mean time (s)">{fmt(metrics.meanTime)}</M>
          <M label="Min time (s)">{fmt(metrics.minTime)}</M>
          <M label="Max time (s)">{fmt(metrics.maxTime)}</M>
          <M label="Stddev time (s)">{fmt(metrics.stddevTime)}</M>
        </DescriptionList>
      </CardContent>
    </Card>
  );
}
