// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.


import type { ReactNode } from "react";
import { Button, Result } from "antd";
import { useNavigate } from "react-router-dom";
import { useCan, type Capability } from "../hooks/useCan";

const DESCRIPTIONS: Record<Capability, string> = {
  viewAll: "Your role can only see its own queries and sessions.",
  cancel: "This page needs the operator or admin role.",
  operate: "This page needs the operator or admin role.",
  admin: "This page is available to admin users only.",
};

/** Route guard: render `children` only when the user has `role`. */
export default function RequireRole({ role, children }: { role: Capability; children: ReactNode }) {
  const allowed = useCan(role);
  const canViewAll = useCan("viewAll");
  const navigate = useNavigate();
  if (allowed) return <>{children}</>;
  return (
    <Result
      status="403"
      title="Not allowed"
      subTitle={DESCRIPTIONS[role]}
      extra={
        <Button type="primary" onClick={() => navigate("/")}>
          {canViewAll ? "Back to dashboard" : "Back to my queries"}
        </Button>
      }
    />
  );
}
