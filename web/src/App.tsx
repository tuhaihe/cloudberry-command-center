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

import { Navigate, Outlet, Routes, Route } from "react-router-dom";
import { lazy, Suspense } from "react";
import { Button, Result, Spin } from "antd";
import Layout from "./components/Layout";
import RequireRole from "./components/RequireRole";
import { useCan } from "./hooks/useCan";
import { useAuth } from "./contexts/AuthContext";
import { LiveUpdatesProvider } from "./contexts/LiveUpdatesContext";
import LoginPage from "./pages/LoginPage";
const AuditLogPage = lazy(() => import("./pages/AuditLogPage"));
const UsersRolesPage = lazy(() => import("./pages/UsersRolesPage"));
const SettingsPage = lazy(() => import("./pages/SettingsPage"));
const AlertsPage = lazy(() => import("./pages/AlertsPage"));
const SqlEditorPage = lazy(() => import("./pages/SqlEditorPage"));
const WorkloadPage = lazy(() => import("./pages/WorkloadPage"));
const UsagePage = lazy(() => import("./pages/UsagePage"));
const WorkloadRulesPage = lazy(() => import("./pages/WorkloadRulesPage"));
const DashboardPage = lazy(() => import("./pages/DashboardPage"));
const SessionsPage = lazy(() => import("./pages/SessionsPage"));
const SessionDetailPage = lazy(() => import("./pages/SessionDetailPage"));
const ErrorsPage = lazy(() => import("./pages/ErrorsPage"));
const LocksPage = lazy(() => import("./pages/LocksPage"));
const QueriesPage = lazy(() => import("./pages/QueriesPage"));
const QueryDetailPage = lazy(() => import("./pages/QueryDetailPage"));
const ExtensionsPage = lazy(() => import("./pages/ExtensionsPage"));
const PXFPage = lazy(() => import("./pages/PXFPage"));
const HostsPage = lazy(() => import("./pages/HostsPage"));
const PidProcInfoPage = lazy(() => import("./pages/PidProcInfoPage"));
const ClusterPage = lazy(() => import("./pages/ClusterPage"));
const TopologyPage = lazy(() => import("./pages/TopologyPage"));
const MaintenancePage = lazy(() => import("./pages/MaintenancePage"));
const ConfigurationPage = lazy(() => import("./pages/ConfigurationPage"));
const StoragePage = lazy(() => import("./pages/StoragePage"));
const DatabasesPage = lazy(() => import("./pages/DatabasesPage"));
const RecommendationsPage = lazy(() => import("./pages/RecommendationsPage"));
const ConfigAdvisorPage = lazy(() => import("./pages/ConfigAdvisorPage"));
const BackupsPage = lazy(() => import("./pages/BackupsPage"));

// Pages load on demand so the first screen does not download every page.
export default function App() {
  const { loading, user, error, retry } = useAuth();
  const canViewAll = useCan("viewAll");
  if (loading) {
    return <FullPageSpin />;
  }
  if (error) {
    return (
      <Result
        status="warning"
        title="Cannot reach Command Center"
        subTitle={error.message}
        extra={<Button type="primary" onClick={retry}>Retry</Button>}
      />
    );
  }
  if (!user) {
    return <LoginPage />;
  }
  return (
    <LiveUpdatesProvider>
      <Suspense fallback={<FullPageSpin />}>
      <Routes>
      <Route element={<Layout />}>
        <Route path="/sessions" element={<SessionsPage />} />
        <Route path="/session/:sessId" element={<SessionDetailPage />} />
        <Route path="/queries" element={<QueriesPage />} />
        <Route path="/query/:ssid/:ccnt" element={<QueryDetailPage />} />
        <Route path="/" element={canViewAll ? <DashboardPage /> : <Navigate to="/queries" replace />} />
        <Route element={<RequireRole role="viewAll"><Outlet /></RequireRole>}>
          <Route path="/locks" element={<LocksPage />} />
          <Route path="/cluster" element={<ClusterPage />} />
          <Route path="/topology" element={<TopologyPage />} />
          <Route path="/maintenance" element={<MaintenancePage />} />
          <Route path="/configuration" element={<ConfigurationPage />} />
          <Route path="/storage" element={<StoragePage />} />
          <Route path="/databases" element={<DatabasesPage />} />
          <Route path="/recommendations" element={<RecommendationsPage />} />
          <Route path="/config-advisor" element={<ConfigAdvisorPage />} />
          <Route path="/backups" element={<BackupsPage />} />
          <Route path="/audit-log" element={<RequireRole role="admin"><AuditLogPage /></RequireRole>} />
          <Route path="/users" element={<RequireRole role="admin"><UsersRolesPage /></RequireRole>} />
          <Route path="/settings" element={<RequireRole role="admin"><SettingsPage /></RequireRole>} />
          <Route path="/errors" element={<ErrorsPage />} />
          <Route path="/alerts" element={<AlertsPage />} />
          <Route path="/sql-editor" element={<SqlEditorPage />} />
          <Route path="/resource-groups" element={<WorkloadPage />} />
          <Route path="/usage" element={<UsagePage />} />
          <Route path="/workload-rules" element={<WorkloadRulesPage />} />
          <Route path="/hosts" element={<HostsPage />} />
          <Route path="/procfs/pid-proc-info" element={<PidProcInfoPage />} />
          <Route path="/components" element={<Navigate to="/extensions" replace />} />
          <Route path="/extensions" element={<ExtensionsPage />} />
          <Route path="/pxf" element={<PXFPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
        </Route>
      </Routes>
      </Suspense>
    </LiveUpdatesProvider>
  );
}

function FullPageSpin() {
  return (
    <div style={{ minHeight: "100vh", display: "flex", alignItems: "center", justifyContent: "center" }}>
      <Spin size="large" />
    </div>
  );
}
