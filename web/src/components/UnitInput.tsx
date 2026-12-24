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
import { InputNumber, Select, Space } from "antd";

const UNITS = {
  seconds: [
    { label: "seconds", factor: 1 },
    { label: "minutes", factor: 60 },
    { label: "hours", factor: 3600 },
  ],
  bytes: [
    { label: "MB", factor: 1024 ** 2 },
    { label: "GB", factor: 1024 ** 3 },
    { label: "TB", factor: 1024 ** 4 },
  ],
};

interface Props {
  id?: string;
  /** In seconds or bytes. */
  value?: number | null;
  onChange?: (value: number | null) => void;
  unit: keyof typeof UNITS;
  min: number;
  "aria-label"?: string;
}

/** A number with a unit to choose. */
export default function UnitInput({ id, value, onChange, unit, min, "aria-label": label }: Props) {
  const units = UNITS[unit];
  const factorOf = (index: number) => units[index]?.factor ?? 1;
  // Start with the largest unit that shows a whole number.
  const [index, setIndex] = useState(() => {
    for (let i = units.length - 1; i > 0; i--) {
      if (value && value % factorOf(i) === 0) return i;
    }
    return 0;
  });
  const shown = value === undefined || value === null ? null : value / factorOf(index);
  const change = (next: number | null, unitIndex: number) =>
    onChange?.(next === null ? null : Math.round(next * factorOf(unitIndex)));
  return (
    <Space.Compact style={{ width: "100%" }}>
      <InputNumber
        id={id}
        aria-label={label}
        min={min}
        value={shown}
        style={{ width: "100%" }}
        onChange={(next) => change(next, index)}
      />
      <Select
        aria-label="Unit"
        value={index}
        style={{ width: 110 }}
        options={units.map((item, i) => ({ value: i, label: item.label }))}
        onChange={(next) => {
          setIndex(next);
          change(shown, next);
        }}
      />
    </Space.Compact>
  );
}
