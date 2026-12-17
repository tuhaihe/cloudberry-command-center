# Issue 86: UI Navigation Groups, Global Time Range and URL-Synced Filters - Implementation Plan

## 概述

Issue 86 是关于重构 Web UI 的结构和导航系统，使其支持多个新页面，同时保持用户界面的一致性和易用性。

## 问题描述

当前 Web UI：
- 有一个平面的八个页面列表
- 每个页面有自己的时间处理和过滤器
- 页面重新加载或分享链接时，过滤器会丢失
- 计划新增多个页面（#58, #62, #63, #64, #78, #65, #60, #79, #83 等）
- 没有统一的导航和布局系统会导致 UI 变得难以导航

## 主要功能需求

### 1. 导航分组（Navigation Groups）【优先级：1 - 基础】
在侧边栏中创建分组导航结构：

```
Top bar: cluster switcher #84 | time range #59 | alerts bell #60 | AI assistant #85 | user menu #46

Overview
  └ Dashboard

Monitoring
  ├ Queries (Running / History tabs #45) → detail: plan replay #66, diagnosis #81
  ├ Sessions
  ├ Locks #61
  ├ Hosts (the current procfs process page moves into the host detail)
  └ Alerts #60

Data
  ├ Databases & Tables #63
  ├ Storage #62
  └ SQL Editor #65

Workload
  ├ Resource Groups #79
  └ Workload Rules #79

Advisor
  ├ Recommendations #80
  └ Config Advisor #78

Operations
  ├ Cluster #58 (actions on the page: recover / rebalance #82, expand / shrink #77)
  ├ Configuration #64
  ├ Backups #83 #75
  └ Components (Extensions #87 + PXF #74)

Admin
  ├ Users & Roles #46
  ├ Audit Log #46
  └ Settings (alert channels, AI, archive, ...)
```

**原则：**
- 按用户想要做什么分组，而不是按数据来自哪里
- 保持 6–7 个顶级组，每个最多 5–6 个项目
- 详情页面不在导航中，而是从列表中打开
- 每个页面都需要的功能放在顶部栏，不在侧边栏

### 2. 全局控制（Global Controls）【优先级：1 - 基础】
在顶部栏中实现：
- **时间范围选择器**（real-time, 1h, 6h, 24h, 7d, custom）
- **集群切换器**（#84，后续实现）
- **告警铃**（#60，后续实现）
- **AI 助手**（#85，后续实现）
- **用户菜单**（#46，后续实现）

### 3. URL 状态同步【优先级：2 - 高】
保持以下内容在 URL 中，以便链接可以分享，页面重新加载时保留状态：
- 过滤器（filters）
- 排序（sorting）
- 分页（paging）
- 时间范围（time range）

技术实现：
- 使用 React Router v6+ 的 search params
- 使用 URL query string 管理状态
- 在组件挂载时从 URL 恢复状态

### 4. 详情抽屉（Detail Drawers）【优先级：2 - 高】
- 在侧面打开行的详情，保持列表及其过滤器可见
- 支持查询、会话和表的详情页面
- 查询详情页面包含 plan replay (#66) 和自动诊断 (#81) 标签

### 5. 通用 UI 组件库【优先级：1 - 基础】
统一整个 UI：
- **一个图表库**：统一使用某个图表库（如 ECharts、Recharts 等）
- **颜色方案**：定义统一的配色方案
- **表格密度**：采用紧凑的表格密度
- **表格数字**：使用 tabular numbers 便于比较
- **空状态和错误状态**：为所有页面定义统一的设计
- **深色模式**：支持系统范围的深色模式

## 实现策略

### PR 分割方案

#### PR 1: 导航结构重构（Navigation Refactor）
**关联 Issue：** #86（主要）、#45（查询/历史标签）
**内容：**
- 重构侧边栏组件为分组导航
- 创建导航数据结构和类型定义
- 实现导航组件库
- 重组现有页面到新的导航结构中
- 移动 PidProcInfoPage 到 Host 详情页面

**测试：**
- 单元测试：导航组件、导航数据结构
- 集成测试：页面导航是否正常工作

---

#### PR 2: 全局时间范围选择器（Global Time Range Selector）
**关联 Issue：** #86（主要）、#59（时间范围）
**内容：**
- 在顶部栏中创建时间范围选择器组件
- 实现时间范围预设（real-time, 1h, 6h, 24h, 7d, custom）
- 创建时间范围上下文（Context）管理全局状态
- 所有页面集成时间范围选择

**测试：**
- 单元测试：时间选择器组件
- 集成测试：时间范围改变时，所有页面数据更新

---

#### PR 3: URL 状态同步（URL State Management）
**关联 Issue：** #86（主要）
**内容：**
- 创建 URL 状态管理工具函数
- 为每个页面实现过滤器、排序、分页的 URL 同步
- 集成查询参数和状态管理
- 支持 URL 分享和书签功能

**测试：**
- 单元测试：URL 参数编码/解码
- 集成测试：页面重新加载时状态恢复

---

#### PR 4: 详情抽屉（Detail Drawers）
**关联 Issue：** #86（主要）、#66（Plan Replay）、#81（自动诊断）
**内容：**
- 创建通用的详情抽屉组件
- 为查询列表实现查询详情抽屉
- 为会话列表实现会话详情抽屉
- 为表列表实现表详情抽屉
- 在查询详情中添加 Plan Replay 和诊断标签

**测试：**
- 单元测试：抽屉组件
- 集成测试：打开和关闭抽屉，列表状态保留

---

#### PR 5: 通用 UI 组件和样式系统（Common UI Components & Styling）
**关联 Issue：** #86（主要）、#69（CSS）
**内容：**
- 统一图表库选择和集成
- 定义和实现统一的颜色方案
- 创建空状态、错误状态的通用组件
- 实现深色模式支持
- 应用 tabular numbers 样式到数据表格

**测试：**
- 单元测试：UI 组件
- 视觉测试：样式一致性

---

## 相关 Issues

下列 Issues 是 #86 的子功能，可以在 PR 中逐步实现或在 #86 完成后独立处理：

| Issue | 描述 | 优先级 |
|-------|------|--------|
| #45 | Queries: Running/History tabs | PR1 | 
| #58 | Cluster health page | 后续 |
| #59 | Global time range | PR2 |
| #60 | Alerts | 后续 |
| #61 | Locks page | 后续 |
| #62 | Storage page | 后续 |
| #63 | Databases & Tables page | 后续 |
| #64 | Configuration page | 后续 |
| #65 | SQL Editor | 后续 |
| #66 | Plan replay | PR4 |
| #69 | CSS/styling | PR5 |
| #74 | PXF page | 后续 |
| #75 | Backups page | 后续 |
| #77 | Cluster expand/shrink actions | 后续 |
| #78 | Config Advisor | 后续 |
| #79 | Workload management | 后续 |
| #80 | Recommendations | 后续 |
| #81 | Automatic diagnosis | PR4 |
| #82 | Cluster recover/rebalance actions | 后续 |
| #83 | Backups page | 后续 |
| #84 | Cluster switcher | 后续 |
| #85 | AI assistant | 后续 |
| #87 | Extensions page | 后续 |

## 设计原则

1. **按用户需求分组**：页面按用户想要执行的操作分组，而不是按数据来源
2. **可发现性**：常用功能容易找到，新用户能快速学会
3. **一致性**：所有页面有统一的外观、行为和交互模式
4. **可分享性**：链接可以分享，包含页面的完整状态
5. **性能**：URL 状态管理不影响应用性能
6. **可访问性**：所有组件支持键盘导航和屏幕阅读器

## 技术栈

- **React**：前端框架
- **React Router v6**：路由和 URL 管理
- **Context API 或 Redux**：全局状态管理
- **Ant Design**：UI 组件库（已在项目中使用）
- **TypeScript**：类型安全
- **CSS 模块或 Tailwind**：样式管理

## 验证计划

每个 PR 都会在内部测试机器（10.13.9.124）上部署，并执行以下验证：

1. **单元测试**：确保所有单元测试通过
2. **集成测试**：确保页面集成正常
3. **手工测试**：
   - 导航是否正常工作
   - 过滤器/排序/分页是否正确保存在 URL 中
   - 页面重新加载后状态是否恢复
   - 链接分享功能是否正常
   - 时间范围改变时，所有页面数据是否正确更新
4. **浏览器兼容性**：测试主要浏览器（Chrome、Firefox、Safari、Edge）

## 时间表

- 预计每个 PR 需要 1-2 周的开发和测试时间
- 总计预计 8-10 周完成所有 5 个 PR
- 可根据需要并行处理相关 Issues

## 下一步

1. 确认实现计划和优先级
2. 开始 PR 1：导航结构重构
3. 在内部测试机器上部署验证
4. 收集反馈和迭代

