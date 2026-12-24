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

import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import PlanText from "./PlanText";

vi.mock("../hooks/useCan", () => ({ useCan: () => true }));

it("shows the whole plan text around the table links", () => {
  const text = [
    "Append  (cost=0.00..9.00 rows=1 width=8)",
    "  ->  Seq Scan on public.orders  (cost=0.00..4.00 rows=1 width=8)",
    "  ->  Index Scan using orders_pkey on orders  (cost=0.00..5.00 rows=1 width=8)",
  ].join("\n");
  const markup = renderToStaticMarkup(
    createElement(MemoryRouter, null, createElement(PlanText, { text, database: "db" })),
  );
  expect(markup.match(/<a /g)).toHaveLength(1);
  expect(markup.replace(/<[^>]+>/g, "").replace(/&gt;/g, ">")).toBe(text);
});
