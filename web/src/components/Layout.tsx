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
import { Outlet, useNavigate, useLocation } from "react-router-dom";
import { Layout as AntLayout, Menu, Button, Tooltip } from "antd";
import {
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SunOutlined,
  MoonOutlined,
} from "@ant-design/icons";
import { useTheme } from "../contexts/ThemeContext";
import { getColors, SIDEBAR_WIDTH, SIDEBAR_COLLAPSED_WIDTH, FONT_MONO } from "../theme";
import { navigationConfig, getAllNavigationItems, getActiveNavItem } from "../navigation";

const { Sider, Content, Footer } = AntLayout;

export default function Layout() {
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const { mode, toggle } = useTheme();
  const c = getColors(mode);

  // Get active navigation item based on current path
  const activeNavItem = getActiveNavItem(location.pathname);
  const selectedKey = activeNavItem?.key ?? "dashboard";

  // Build menu items from navigation config
  const menuItems = navigationConfig.groups.map((group) => ({
    type: "group" as const,
    label: group.label,
    children: group.items.map((item) => ({
      key: item.key,
      icon: item.icon,
      label: item.label,
      path: item.path,
    })),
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
          overflow: "auto",
          height: "100vh",
          position: "fixed",
          left: 0,
          top: 0,
          bottom: 0,
          zIndex: 10,
        }}
      >
        {/* Logo / Title */}
        <div
          style={{
            padding: collapsed ? "20px 0" : "20px 16px",
            textAlign: collapsed ? "center" : "left",
            borderBottom: `1px solid ${c.border}`,
            marginBottom: 8,
            cursor: "pointer",
          }}
          onClick={() => navigate("/")}
        >
          <span
            style={{
              color: c.cyan,
              fontSize: collapsed ? 20 : 16,
              fontWeight: 700,
              fontFamily: FONT_MONO,
              whiteSpace: "nowrap",
              letterSpacing: collapsed ? 0 : 1,
            }}
          >
            {collapsed ? "🐘" : (
              <>
                <span style={{ display: "block" }}>Apache Cloudberry</span>
                <span style={{ display: "block", fontSize: 12, letterSpacing: 0 }}>Command Center</span>
              </>
            )}
          </span>
        </div>

        {/* Navigation menu */}
        <Menu
          theme={mode === "dark" ? "dark" : "light"}
          mode="inline"
          selectedKeys={[selectedKey]}
          items={menuItems}
          onClick={({ key }) => {
            const item = getAllNavigationItems().find((it) => it.key === key);
            if (item) {
              navigate(item.path);
            }
          }}
          style={{
            background: "transparent",
            borderRight: "none",
            fontFamily: FONT_MONO,
          }}
        />

        {/* Bottom controls: theme toggle + collapse toggle */}
        <div
          style={{
            position: "absolute",
            bottom: 0,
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
            padding: 24,
            minHeight: "calc(100vh - 48px)",
            background: c.bgMain,
          }}
        >
          <Outlet />
        </Content>
        <Footer
          style={{
            textAlign: "center",
            color: c.textSecondary,
            background: "transparent",
            padding: "12px 24px",
            fontFamily: FONT_MONO,
            fontSize: 12,
            borderTop: `1px solid ${c.border}`,
          }}
        >
          Apache Cloudberry Command Center
        </Footer>
      </AntLayout>
    </AntLayout>
  );
}
