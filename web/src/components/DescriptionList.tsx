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
import { cn } from "@/lib/utils";

/**
 * Key/value grid — a responsive <dl> grid for detail pages.
 *
 *   <DescriptionList columns={3}>
 *     <DescriptionItem label="User">gpadmin</DescriptionItem>
 *     <DescriptionItem label="Query" span="full">...</DescriptionItem>
 *   </DescriptionList>
 */
const colClass: Record<number, string> = {
  1: "sm:grid-cols-1",
  2: "sm:grid-cols-2",
  3: "sm:grid-cols-2 lg:grid-cols-3",
  4: "sm:grid-cols-2 lg:grid-cols-4",
};

export function DescriptionList({
  columns = 3,
  className,
  children,
}: {
  columns?: 1 | 2 | 3 | 4;
  className?: string;
  children: ReactNode;
}) {
  return <dl className={cn("grid grid-cols-1 gap-x-6 gap-y-4", colClass[columns], className)}>{children}</dl>;
}

export function DescriptionItem({
  label,
  span,
  className,
  children,
}: {
  label: ReactNode;
  span?: "full" | 2;
  className?: string;
  children?: ReactNode;
}) {
  const empty = children === undefined || children === null || children === "";
  return (
    <div className={cn("min-w-0 space-y-1", span === "full" && "col-span-full", span === 2 && "sm:col-span-2", className)}>
      <dt className="text-xs font-medium text-muted-foreground">{label}</dt>
      <dd className="text-sm break-words">{empty ? <span className="text-muted-foreground">—</span> : children}</dd>
    </div>
  );
}
