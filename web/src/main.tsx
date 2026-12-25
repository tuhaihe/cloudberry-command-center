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

import React, { useEffect } from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { ConfigProvider, theme, type ThemeConfig } from "antd";
import App from "./App";
import { ThemeProvider, useTheme } from "./contexts/ThemeContext";
import { TimeRangeProvider } from "./contexts/TimeRangeContext";
import { AuthProvider } from "./contexts/AuthContext";
import { getColors, FONT_UI } from "./theme";
import "./index.css";
import { splitSsoError } from "./sso";

// After an upgrade, an open page cannot load the scripts of the old build. Load
// the new build, but not again and again if the scripts are really missing.
window.addEventListener("vite:preloadError", () => {
  const key = "cloudberry-command-center-reloaded-at";
  if (Date.now() - Number(sessionStorage.getItem(key)) < 60_000) return;
  sessionStorage.setItem(key, String(Date.now()));
  window.location.reload();
});

function ThemedApp() {
  const { mode } = useTheme();
  const c = getColors(mode);
  const isDark = mode === "dark";

  const themeConfig: ThemeConfig = {
    algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm,
    token: {
      colorPrimary: c.primary,
      colorBgContainer: c.bgCard,
      colorBgLayout: c.bgMain,
      colorBgElevated: c.bgElevated,
      colorBorder: c.border,
      colorBorderSecondary: c.border,
      colorText: c.textPrimary,
      colorTextSecondary: c.textSecondary,
      colorTextTertiary: c.textSecondary,
      colorTextQuaternary: c.textSecondary,
      borderRadius: 6,
      fontFamily: FONT_UI,
      fontSize: 13,
      fontSizeSM: 12,
      fontSizeLG: 15,
      fontSizeHeading3: 20,
      fontWeightStrong: 600,
      controlHeight: 30,
      controlHeightSM: 24,
      controlHeightLG: 36,
      colorPrimaryHover: c.primaryHover,
      colorPrimaryActive: c.primaryHover,
      colorBgSpotlight: c.tooltipBg,
      colorTextLightSolid: "#ffffff",
      colorLink: c.primary,
      colorLinkHover: c.primaryHover,
      colorSuccess: c.green,
      colorWarning: c.yellow,
      colorError: c.red,
      colorInfo: c.primary,
    },
    components: {
      Layout: {
        siderBg: c.bgSidebar,
        bodyBg: c.bgMain,
        headerBg: c.bgSidebar,
        footerBg: "transparent",
      },
      Menu: {
        itemBg: "transparent",
        itemSelectedBg: c.bgSelected,
        itemHoverBg: c.bgSidebarHover,
        itemColor: c.textSecondary,
        itemSelectedColor: c.primary,
        itemHeight: 32,
        itemBorderRadius: 6,
        itemMarginInline: 6,
        groupTitleColor: c.textSecondary,
        groupTitleFontSize: 11,
        darkItemBg: "transparent",
        darkItemSelectedBg: c.bgSelected,
        darkItemHoverBg: c.bgSidebarHover,
        darkItemColor: c.textSecondary,
        darkItemSelectedColor: c.primary,
        darkGroupTitleColor: c.textSecondary,
      },
      Card: {
        colorBgContainer: c.bgCard,
        colorBorderSecondary: c.border,
        bodyPadding: 12,
        headerHeight: 40,
        headerFontSize: 14,
      },
      Table: {
        colorBgContainer: c.bgCard,
        headerBg: c.bgCode,
        headerColor: c.textSecondary,
        cellFontSize: 13,
        cellFontSizeSM: 12,
        cellPaddingBlock: 8,
        cellPaddingInline: 10,
        cellPaddingBlockSM: 6,
        cellPaddingInlineSM: 8,
        headerSplitColor: "transparent",
        rowHoverBg: c.bgHover,
        borderColor: c.border,
        headerBorderRadius: 4,
      },
      Button: {
        primaryShadow: "none",
        defaultShadow: "none",
        dangerShadow: "none",
        fontWeight: 500,
      },
      Descriptions: {
        colorBgContainer: c.bgCard,
        labelBg: isDark ? c.bgSidebar : c.bgCode,
        colorSplit: c.border,
      },
      Modal: {
        contentBg: c.bgCard,
        headerBg: c.bgCard,
        footerBg: c.bgCard,
      },
      Input: {
        colorBgContainer: isDark ? c.bgCode : "#ffffff",
        colorBorder: c.border,
        activeBorderColor: c.primary,
        hoverBorderColor: c.borderActive,
      },
      Select: {
        colorBgContainer: isDark ? c.bgCode : "#ffffff",
        colorBorder: c.border,
        optionSelectedBg: c.bgSelected,
      },
      InputNumber: {
        colorBgContainer: isDark ? c.bgCode : "#ffffff",
        colorBorder: c.border,
      },
      Switch: {
        colorPrimary: c.primary,
      },
      Collapse: {
        colorBgContainer: c.bgCard,
        colorBorder: c.border,
        headerBg: isDark ? c.bgSidebar : c.bgCode,
      },
      Statistic: {
        colorTextDescription: c.textSecondary,
      },
      Tag: {
        colorBgContainer: isDark ? c.bgCode : c.bgCode,
        colorBorder: c.border,
      },
      Spin: {
        colorPrimary: c.primary,
      },
      Alert: {
        colorInfoBg: c.primarySoft,
        colorInfoBorder: c.border,
        colorWarningBg: c.alertWarningBg,
        colorWarningBorder: c.alertWarningBorder,
      },
      Pagination: {
        colorBgContainer: c.bgCard,
      },
    },
  };
  // Dialogs and messages opened with Modal.confirm() and message.*() render
  // outside of this tree and need the theme too.
  useEffect(() => {
    ConfigProvider.config({
      holderRender: (children) => <ConfigProvider theme={themeConfig}>{children}</ConfigProvider>,
    });
  });

  return (
    <ConfigProvider theme={themeConfig}>
      <BrowserRouter>
        <TimeRangeProvider>
          <AuthProvider initialSsoError={ssoError}>
            <App />
          </AuthProvider>
        </TimeRangeProvider>
      </BrowserRouter>
    </ConfigProvider>
  );
}

// Before the router reads the address, so that a reload does not show it again.
const { code: ssoError, search } = splitSsoError(window.location.search);
if (ssoError !== null) {
  window.history.replaceState(null, "", window.location.pathname + search);
}

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ThemedApp />
    </ThemeProvider>
  </React.StrictMode>,
);
