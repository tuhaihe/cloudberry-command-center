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
  DashboardOutlined,
  UserOutlined,
  CodeOutlined,
  ClusterOutlined,
  AppstoreOutlined,
  UnlockOutlined,
  AlertOutlined,
  DatabaseOutlined,
  SettingOutlined,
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
    timeRange: false, // TODO: #59
    alerts: false, // TODO: #60
    aiAssistant: false, // TODO: #85
    userMenu: false, // TODO: #46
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
          path: "/locks", // TODO: #61
        },
        {
          key: "hosts",
          label: "Hosts",
          icon: <ClusterOutlined />,
          path: "/hosts",
        },
        {
          key: "alerts",
          label: "Alerts",
          icon: <AlertOutlined />,
          path: "/alerts", // TODO: #60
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
          path: "/databases", // TODO: #63
        },
        {
          key: "storage",
          label: "Storage",
          icon: <DatabaseOutlined />,
          path: "/storage", // TODO: #62
        },
        {
          key: "sql-editor",
          label: "SQL Editor",
          icon: <CodeOutlined />,
          path: "/sql-editor", // TODO: #65
        },
      ],
    },
    {
      key: "workload",
      label: "Workload",
      items: [
        {
          key: "resource-groups",
          label: "Resource Groups",
          icon: <AppstoreOutlined />,
          path: "/resource-groups", // TODO: #79
        },
        {
          key: "workload-rules",
          label: "Workload Rules",
          icon: <SettingOutlined />,
          path: "/workload-rules", // TODO: #79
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
          icon: <AppstoreOutlined />,
          path: "/recommendations", // TODO: #80
        },
        {
          key: "config-advisor",
          label: "Config Advisor",
          icon: <SettingOutlined />,
          path: "/config-advisor", // TODO: #78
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
          icon: <ClusterOutlined />,
          path: "/cluster", // TODO: #58
        },
        {
          key: "configuration",
          label: "Configuration",
          icon: <SettingOutlined />,
          path: "/configuration", // TODO: #64
        },
        {
          key: "backups",
          label: "Backups",
          icon: <AppstoreOutlined />,
          path: "/backups", // TODO: #83
        },
        {
          key: "components",
          label: "Components",
          icon: <AppstoreOutlined />,
          path: "/components", // TODO: #87 & #74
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
          icon: <UserOutlined />,
          path: "/users", // TODO: #46
        },
        {
          key: "audit-log",
          label: "Audit Log",
          icon: <AppstoreOutlined />,
          path: "/audit-log", // TODO: #46
        },
        {
          key: "settings",
          label: "Settings",
          icon: <SettingOutlined />,
          path: "/settings", // TODO: alert channels, AI, archive, etc.
        },
      ],
    },
  ],
};
