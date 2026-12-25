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

import { Suspense, useState, type CSSProperties } from "react";
import { Outlet, useNavigate, useLocation } from "react-router-dom";
import { Layout as AntLayout, Menu, Button, Space, Spin, Tooltip } from "antd";
import {
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SunOutlined,
  MoonOutlined,
} from "@ant-design/icons";
import { useTheme } from "../contexts/ThemeContext";
import { getColors, SIDEBAR_WIDTH, SIDEBAR_COLLAPSED_WIDTH, FONT_UI } from "../theme";
import { navigationConfig, getAllNavigationItems, getActiveNavItem, getVisibleGroups } from "../navigation";
import TimeRangeSelector from "./TimeRangeSelector";
import LiveUpdatesControl from "./LiveUpdatesControl";
import UserMenu from "./UserMenu";
import { useAuth } from "../contexts/AuthContext";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { getSqlMeta } from "../api/sql";
import { ApiError } from "../api/http";

const { Sider, Content, Footer } = AntLayout;

export default function Layout() {
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const { mode, toggle } = useTheme();
  const { enabled: authEnabled, user } = useAuth();
  const isAdmin = useCan("admin");
  const canViewAll = useCan("viewAll");
  const c = getColors(mode);
  // The SQL editor can be turned off or limited to some roles; the meta
  // endpoint answers 403 when the current role may not use it.
  const sqlMeta = useApi(
    (signal) => (canViewAll ? getSqlMeta({ signal }) : Promise.resolve(null)),
    [user?.username, user?.role],
  );
  const sqlEditorVisible = (() => {
    if (sqlMeta.data) {
      const roles = sqlMeta.data.allowedRoles ?? [];
      const roleAllowed = !authEnabled || roles.length === 0 || (user ? roles.includes(user.role) : false);
      return sqlMeta.data.enabled && roleAllowed;
    }
    if (sqlMeta.error instanceof ApiError && sqlMeta.error.status === 403) return false;
    // Unknown yet, or a transient error: keep the entry; the page explains errors.
    return !sqlMeta.loading;
  })();

  // Get active navigation item based on current path
  const activeNavItem = getActiveNavItem(location.pathname);
  const selectedKey = activeNavItem?.key ?? "dashboard";
  const showTimeRange =
    location.pathname === "/" ||
    location.pathname === "/hosts" ||
    (location.pathname === "/usage" &&
      new URLSearchParams(location.search).get("tab") !== "reports") ||
    location.pathname === "/errors" ||
    (location.pathname === "/queries" &&
      new URLSearchParams(location.search).get("tab") === "history");

  const plannedBadgeStyle: CSSProperties = {
    flexShrink: 0,
    padding: "0 4px",
    border: `1px solid ${c.borderActive}`,
    borderRadius: 3,
    color: c.textSecondary,
    fontSize: 9,
    lineHeight: "14px",
    letterSpacing: 0.3,
    textTransform: "uppercase",
  };

  // Build menu items from navigation config
  const menuItems = getVisibleGroups({ viewAll: canViewAll, admin: isAdmin })
    .map((group) => ({
    type: "group" as const,
    label: group.label,
    children: group.items
      .filter((item) => item.key !== "sql-editor" || sqlEditorVisible)
      .map((item) => {
      const label = item.planned ? (
        <span
          style={{
            display: "inline-flex",
            alignItems: "center",
            gap: 4,
            maxWidth: "100%",
          }}
        >
          <span
            style={{
              overflow: "hidden",
              textOverflow: "ellipsis",
              whiteSpace: "nowrap",
              fontSize: 13,
            }}
          >
            {item.label}
          </span>
          <span
            style={plannedBadgeStyle}
            title="Planned - not implemented yet"
          >
            Soon
          </span>
        </span>
      ) : (
        item.label
      );

      return {
        key: item.key,
        icon: item.icon,
        label,
        // Planned pages have no route yet. Keep the entry visible but make
        // it non-clickable instead of navigating to a blank page.
        disabled: item.planned === true,
        title: item.planned
          ? `${item.label} - planned, not implemented yet`
          : undefined,
        path: item.path,
      };
    }),
  }));

  return (
    <AntLayout style={{ minHeight: "100vh" }}>
      <Sider
        width={SIDEBAR_WIDTH}
        collapsedWidth={SIDEBAR_COLLAPSED_WIDTH}
        collapsible
        collapsed={collapsed}
        onCollapse={setCollapsed}
        trigger={null}
        style={{
          background: c.bgSidebar,
          borderRight: `1px solid ${c.border}`,
          overflow: "hidden",
          height: "100vh",
          position: "fixed",
          left: 0,
          top: 0,
          bottom: 0,
          zIndex: 10,
        }}
      >
        <div
          style={{
            display: "flex",
            flexDirection: "column",
            height: "100vh",
          }}
        >
          {/* Logo / Title */}
          <div
            style={{
              flexShrink: 0,
              padding: collapsed ? "14px 0" : "14px 16px 12px",
              textAlign: collapsed ? "center" : "left",
              borderBottom: `1px solid ${c.border}`,
              marginBottom: 6,
              cursor: "pointer",
            }}
            onClick={() => navigate("/")}
          >
            {collapsed ? (
              <img
                src="/cloudberry-mark.svg"
                alt="Apache Cloudberry"
                style={{ width: 30, height: "auto", display: "inline-block" }}
              />
            ) : (
              <>
                <img
                  src={mode === "dark" ? "/cloudberry-logo-dark.svg" : "/cloudberry-logo-light.svg"}
                  alt="Apache Cloudberry"
                  style={{ width: 172, maxWidth: "100%", height: "auto", display: "block" }}
                />
                <span
                  style={{
                    display: "block",
                    marginTop: 6,
                    color: c.textSecondary,
                    fontSize: 11,
                    fontFamily: FONT_UI,
                    fontWeight: 500,
                    letterSpacing: 0.2,
                  }}
                >
                  Command Center
                </span>
              </>
            )}
          </div>

          {/* Navigation menu: scrolls independently above the bottom controls */}
          <div
            style={{
              flex: 1,
              minHeight: 0,
              overflowY: "auto",
              overflowX: "hidden",
            }}
          >
            <Menu
              theme={mode === "dark" ? "dark" : "light"}
              mode="inline"
              selectedKeys={[selectedKey]}
              items={menuItems}
              onClick={({ key }) => {
                const item = getAllNavigationItems().find((it) => it.key === key);
                if (item && !item.planned) {
                  navigate(item.path);
                }
              }}
              style={{
                background: "transparent",
                borderRight: "none",
              }}
            />
          </div>

          {/* Bottom controls: theme toggle + collapse toggle */}
          <div
            style={{
              flexShrink: 0,
              width: "100%",
              borderTop: `1px solid ${c.border}`,
              padding: "8px 0",
              textAlign: "center",
              display: "flex",
              flexDirection: collapsed ? "column" : "row",
              justifyContent: "center",
              gap: 4,
            }}
          >
            <Tooltip title={mode === "dark" ? "Switch to light theme" : "Switch to dark theme"}>
              <Button
                type="text"
                icon={mode === "dark" ? <SunOutlined /> : <MoonOutlined />}
                onClick={toggle}
                style={{
                  color: c.textSecondary,
                  fontSize: 16,
                  flex: collapsed ? undefined : 1,
                }}
              />
            </Tooltip>
            <Button
              type="text"
              icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={() => setCollapsed(!collapsed)}
              style={{
                color: c.textSecondary,
                fontSize: 16,
                flex: collapsed ? undefined : 1,
              }}
            />
          </div>
        </div>
      </Sider>

      {/* Main content area */}
      <AntLayout
        style={{
          marginLeft: collapsed ? SIDEBAR_COLLAPSED_WIDTH : SIDEBAR_WIDTH,
          transition: "margin-left 0.2s",
          background: c.bgMain,
        }}
      >
        <Content
          style={{
            minHeight: "calc(100vh - 48px)",
            background: c.bgMain,
          }}
        >
          {navigationConfig.topBarItems?.timeRange && (
            <div
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "flex-end",
                minHeight: 48,
                padding: "7px 20px",
                borderBottom: `1px solid ${c.border}`,
                background: c.bgCard,
                position: "sticky",
                top: 0,
                zIndex: 8,
              }}
            >
              <Space size={16} wrap>
                <LiveUpdatesControl />
                {showTimeRange && <TimeRangeSelector />}
                <UserMenu />
              </Space>
            </div>
          )}
          <div style={{ padding: "16px 20px 24px" }}>
            {/* Pages are lazy-loaded; keep the menu and header while one loads. */}
            <Suspense fallback={<div style={{ padding: 48, textAlign: "center" }}><Spin /></div>}>
              <Outlet />
            </Suspense>
          </div>
        </Content>
        <Footer
          style={{
            textAlign: "center",
            color: c.textSecondary,
            background: "transparent",
            padding: "10px 20px",
            fontFamily: FONT_UI,
            fontSize: 11,
            borderTop: `1px solid ${c.border}`,
          }}
        >
          Apache Cloudberry Command Center
        </Footer>
      </AntLayout>
    </AntLayout>
  );
}
