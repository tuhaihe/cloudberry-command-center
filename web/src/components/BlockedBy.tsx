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


import { Button } from "antd";
import { useNavigate } from "react-router-dom";

/** The server sends this ID when the user may not see the blocking session. */
export const HIDDEN_BLOCKER = -1;

export function blockedByText(sessId: number | undefined): string {
  if (!sessId) return "";
  return sessId === HIDDEN_BLOCKER ? "Another session" : String(sessId);
}

/** The session that blocks this one, as a link when the user may open it. */
export default function BlockedBy({ sessId }: { sessId: number | undefined }) {
  const navigate = useNavigate();
  if (!sessId || sessId === HIDDEN_BLOCKER) return <>{blockedByText(sessId)}</>;
  return (
    <Button type="link" className="mono" onClick={() => navigate(`/session/${sessId}`)}>
      {sessId}
    </Button>
  );
}
