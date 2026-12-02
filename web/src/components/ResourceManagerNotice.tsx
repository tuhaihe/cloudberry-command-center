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

import { Info } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import ErrorAlert from "./ErrorAlert";

export default function ResourceManagerNotice({ mode, error }: { mode?: string; error: Error | null }) {
  if (error) return <ErrorAlert error={error} />;
  if (mode !== "queue") return null;
  return (
    <Alert>
      <Info />
      <AlertDescription>
        This cluster uses resource queues. Resource group fields and actions do not apply.
      </AlertDescription>
    </Alert>
  );
}
