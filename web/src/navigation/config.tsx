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

import {
  ApartmentOutlined,
  BarChartOutlined,
  ApiOutlined,
  AppstoreAddOutlined,
  BulbOutlined,
  CloudDownloadOutlined,
  ConsoleSqlOutlined,
  ControlOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  DesktopOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  GatewayOutlined,
  HddOutlined,
  SlidersOutlined,
  TeamOutlined,
  UserOutlined,
  CodeOutlined,
  UnlockOutlined,
  BugOutlined,
  AlertOutlined,
  DatabaseOutlined,
  SettingOutlined,
  ToolOutlined,
} from "@ant-design/icons";
import { NavigationConfig } from "./types";

/**
 * Navigation structure for the application.
 * 
 * This follows the design from Issue #86:
 * - Navigation groups organize pages by user action, not data source
 * - 6-7 top-level groups with at most 5-6 items each
 * - Detail pages open from lists, not in navigation
 * - Common features (time range, alerts, etc.) go in top bar
 */
export const navigationConfig: NavigationConfig = {
  topBarItems: {
    clusterSwitcher: false, // TODO: #84
    timeRange: true,
    alerts: false, // TODO: #60
    aiAssistant: false, // TODO: #85
    userMenu: true,
  },
  groups: [
    {
      key: "overview",
      label: "Overview",
      items: [
        {
          key: "dashboard",
          label: "Dashboard",
          icon: <DashboardOutlined />,
          path: "/",
        },
        {
          key: "topology",
          label: "Cluster Topology",
          icon: <GatewayOutlined />,
          path: "/topology",
        },
      ],
    },
    {
      key: "monitoring",
      label: "Monitoring",
      items: [
        {
          key: "queries",
          label: "Queries",
          icon: <CodeOutlined />,
          path: "/queries",
        },
        {
          key: "sessions",
          label: "Sessions",
          icon: <UserOutlined />,
          path: "/sessions",
        },
        {
          key: "locks",
          label: "Locks",
          icon: <UnlockOutlined />,
          path: "/locks",
        },
        {
          key: "hosts",
          label: "Hosts",
          icon: <DesktopOutlined />,
          path: "/hosts",
        },
        {
          key: "errors",
          label: "Errors",
          icon: <BugOutlined />,
          path: "/errors",
        },
        {
          key: "alerts",
          label: "Alerts",
          icon: <AlertOutlined />,
          path: "/alerts",
        },
      ],
    },
    {
      key: "data",
      label: "Data",
      items: [
        {
          key: "databases",
          label: "Databases & Tables",
          icon: <DatabaseOutlined />,
          path: "/databases",
        },
        {
          key: "storage",
          label: "Storage",
          icon: <HddOutlined />,
          path: "/storage",
        },
        {
          key: "sql-editor",
          label: "SQL Editor",
          icon: <ConsoleSqlOutlined />,
          path: "/sql-editor",
        },
      ],
    },
    {
      key: "workload",
      label: "Workload",
      items: [
        {
          key: "resource-groups",
          label: "Resources",
          icon: <ApartmentOutlined />,
          path: "/resource-groups",
        },
        {
          key: "workload-rules",
          label: "Workload Rules",
          icon: <SlidersOutlined />,
          path: "/workload-rules",
        },
        {
          key: "usage",
          label: "Usage",
          icon: <BarChartOutlined />,
          path: "/usage",
        },
      ],
    },
    {
      key: "advisor",
      label: "Advisor",
      items: [
        {
          key: "recommendations",
          label: "Recommendations",
          icon: <BulbOutlined />,
          path: "/recommendations",
        },
        {
          key: "config-advisor",
          label: "Config Advisor",
          icon: <ExperimentOutlined />,
          path: "/config-advisor",
        },
      ],
    },
    {
      key: "operations",
      label: "Operations",
      items: [
        {
          key: "cluster",
          label: "Cluster",
          icon: <DeploymentUnitOutlined />,
          path: "/cluster",
        },
        {
          key: "maintenance",
          label: "Maintenance",
          icon: <ToolOutlined />,
          path: "/maintenance",
        },
        {
          key: "configuration",
          label: "Database Config",
          icon: <ControlOutlined />,
          path: "/configuration",
        },
        {
          key: "backups",
          label: "Backups",
          icon: <CloudDownloadOutlined />,
          path: "/backups",
        },
        {
          key: "pxf",
          label: "PXF",
          icon: <ApiOutlined />,
          path: "/pxf",
        },
        {
          key: "components",
          label: "Extensions",
          icon: <AppstoreAddOutlined />,
          path: "/extensions",
        },
      ],
    },
    {
      key: "admin",
      label: "Admin",
      items: [
        {
          key: "users",
          label: "Users & Roles",
          icon: <TeamOutlined />,
          path: "/users",
        },
        {
          key: "audit-log",
          label: "Audit Log",
          icon: <FileSearchOutlined />,
          path: "/audit-log",
        },
        {
          key: "settings",
          label: "Settings",
          icon: <SettingOutlined />,
          path: "/settings",
        },
      ],
    },
  ],
};
