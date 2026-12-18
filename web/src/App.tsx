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

import { Routes, Route } from "react-router-dom";
import Layout from "./components/Layout";
import DashboardPage from "./pages/DashboardPage";
import SessionsPage from "./pages/SessionsPage";
import SessionDetailPage from "./pages/SessionDetailPage";
import QueriesPage from "./pages/QueriesPage";
import QueryDetailPage from "./pages/QueryDetailPage";
import ExtensionsPage from "./pages/ExtensionsPage";
import HostsPage from "./pages/HostsPage";
import PidProcInfoPage from "./pages/PidProcInfoPage";
import ClusterPage from "./pages/ClusterPage";
import ConfigurationPage from "./pages/ConfigurationPage";

export default function App() {
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route path="/" element={<DashboardPage />} />
        <Route path="/sessions" element={<SessionsPage />} />
        <Route path="/session/:sessId" element={<SessionDetailPage />} />
        <Route path="/queries" element={<QueriesPage />} />
        <Route path="/query/:ssid/:ccnt" element={<QueryDetailPage />} />
        <Route path="/cluster" element={<ClusterPage />} />
        <Route path="/configuration" element={<ConfigurationPage />} />
        <Route path="/hosts" element={<HostsPage />} />
        <Route path="/procfs/pid-proc-info" element={<PidProcInfoPage />} />
        <Route path="/extensions" element={<ExtensionsPage />} />
      </Route>
    </Routes>
  );
}
