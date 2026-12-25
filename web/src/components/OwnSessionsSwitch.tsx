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

import { Space, Switch, Tooltip, Typography } from "antd";
import { useSearchParams } from "react-router-dom";

const PARAM = "show_own";

/** Whether the URL asks to show the rows of Command Center itself. */
export function useShowOwn(): boolean {
  const [searchParams] = useSearchParams();
  return searchParams.get(PARAM) === "true";
}

const PLURAL = { query: "queries", session: "sessions" };

export function hiddenOwnText(hidden: number, noun: keyof typeof PLURAL): string {
  return `${hidden} Command Center ${hidden === 1 ? noun : PLURAL[noun]} hidden`;
}

interface Props {
  noun: keyof typeof PLURAL;
  /** Rows the server left out, on all pages. */
  hidden: number;
  onChange: () => void;
}

/**
 * Shows or hides the rows of Command Center itself and keeps the choice in the
 * URL. The number of hidden rows stays visible, because another client that
 * uses the service role can take the same application name.
 */
export default function OwnSessionsSwitch({ noun, hidden, onChange }: Props) {
  const [, setSearchParams] = useSearchParams();
  const checked = useShowOwn();
  return (
    <Space size={8}>
      <Tooltip
        trigger={["hover", "focus"]}
        title={
          <>
            Show the {PLURAL[noun]} that Command Center runs to monitor the cluster.
            SQL editor {PLURAL[noun]} are always shown.
            {noun === "session" && " If Command Center connects as a system user such as gpadmin, also turn on System."}
          </>
        }
      >
        <Switch
          checkedChildren="Command Center"
          unCheckedChildren="Command Center"
          checked={checked}
          onChange={(show) => {
            setSearchParams((previous) => {
              const next = new URLSearchParams(previous);
              if (show) next.set(PARAM, "true");
              else next.delete(PARAM);
              return next;
            }, { replace: true });
            onChange();
          }}
        />
      </Tooltip>
      {hidden > 0 && (
        <Typography.Text type="secondary">{hiddenOwnText(hidden, noun)}</Typography.Text>
      )}
    </Space>
  );
}
