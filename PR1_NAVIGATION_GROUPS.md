# PR 1: Navigation Groups Structure - Issue #86

## Summary

Implement the foundational navigation system outlined in Issue #86. This refactors the Web UI from a flat list of pages into organized navigation groups that reflect user workflows.

## Changes

### Core Components

1. **Navigation Type System** (`web/src/navigation/types.ts`)
   - `NavigationItem`: Individual page in navigation
   - `NavigationGroup`: Collection of related pages
   - `NavigationConfig`: Full navigation configuration

2. **Navigation Configuration** (`web/src/navigation/config.tsx`)
   - Seven navigation groups: Overview, Monitoring, Data, Workload, Advisor, Operations, Admin
   - All planned pages with their paths and icons
   - Prepared for future top-bar features (cluster switcher, time range, alerts, AI assistant, user menu)

3. **Navigation Utilities** (`web/src/navigation/utils.ts`)
   - `getAllNavigationItems()`: Flat list of all items
   - `findNavItemByPath()` / `findNavItemByKey()`: Item lookup
   - `getActiveNavItem()`: Determine active item from pathname (with detail page support)
   - `getNavGroupForItem()`: Find an item's parent group
   - `convertToAntMenuItems()`: Convert to Ant Design menu format

4. **Updated Layout Component** (`web/src/components/Layout.tsx`)
   - Integrates new navigation config
   - Builds menu from navigation groups dynamically
   - Handles navigation based on item key → path mapping
   - Maintains existing sidebar collapse and theme toggle

### Documentation & Testing

- **README.md**: Comprehensive guide for using the navigation system
- **utils.test.ts**: Manual test functions for navigation utilities

## Related Issues

- **Main**: #86 - UI: navigation groups, global time range and URL-synced filters
- **Related navigation items**:
  - #58: Cluster health page
  - #59: Global time range
  - #60: Alerts feature
  - #61: Locks page
  - #62: Storage page
  - #63: Databases & Tables page
  - #64: Configuration page
  - #65: SQL Editor
  - #74: PXF page
  - #75: Backups page
  - #78: Config Advisor
  - #79: Workload management
  - #80: Recommendations
  - #83: Backups page
  - #87: Components/Extensions page

## Design Principles (from Issue #86)

1. **Group by user action**: Pages grouped by what users want to do, not data source
2. **Limited scope**: 6–7 top-level groups with at most 5–6 items each
3. **Clear hierarchy**: Detail pages open from lists, not in navigation
4. **Future-ready**: Top bar prepared for common features (time range, alerts, etc.)

## Navigation Structure

```
Top bar: cluster switcher | time range | alerts bell | AI assistant | user menu

Overview
  └ Dashboard

Monitoring
  ├ Queries (detail: plan replay, diagnosis)
  ├ Sessions
  ├ Locks
  ├ Hosts
  └ Alerts

Data
  ├ Databases & Tables
  ├ Storage
  └ SQL Editor

Workload
  ├ Resource Groups
  └ Workload Rules

Advisor
  ├ Recommendations
  └ Config Advisor

Operations
  ├ Cluster (with actions: recover, rebalance, expand, shrink)
  ├ Configuration
  ├ Backups
  └ Components (Extensions + PXF)

Admin
  ├ Users & Roles
  ├ Audit Log
  └ Settings (alert channels, AI, archive, ...)
```

## Testing Checklist

- [ ] TypeScript compilation: `npx tsc --noEmit` ✓
- [ ] Web UI build: `npm run build` ✓
- [ ] Manual tests in `utils.test.ts`
- [ ] Navigation active state works for all current pages:
  - [ ] Dashboard (/)
  - [ ] Sessions (/sessions)
  - [ ] Queries (/queries)
  - [ ] Hosts (/hosts)
  - [ ] Extensions (/extensions)
- [ ] Detail pages highlight correct parent item:
  - [ ] /query/123/456 highlights Queries
  - [ ] /session/789 highlights Sessions
- [ ] Sidebar collapse/expand works
- [ ] Theme toggle still works
- [ ] All icons display correctly

## Deployment Notes

1. This PR introduces the navigation structure but doesn't yet implement:
   - Global time range selector (PR 2)
   - URL state synchronization (PR 3)
   - Detail drawers (PR 4)
   - Common UI components & styles (PR 5)

2. The navigation currently shows future pages marked with TODO comments. These will be implemented as separate PRs.

3. The Layout component remains backward-compatible with existing routes.

## Next Steps

1. Merge this PR
2. PR 2: Implement global time range selector in top bar
3. PR 3: Add URL state synchronization for filters and time range
4. PR 4: Implement detail drawers for queries, sessions, etc.
5. PR 5: Add common UI components and styling system

## Files Changed

- `web/src/navigation/types.ts` (NEW)
- `web/src/navigation/config.tsx` (NEW)
- `web/src/navigation/utils.ts` (NEW)
- `web/src/navigation/utils.test.ts` (NEW)
- `web/src/navigation/index.ts` (NEW)
- `web/src/navigation/README.md` (NEW)
- `web/src/components/Layout.tsx` (MODIFIED)

## Branch

`feat/issue86-navigation-groups`

## Commits

1. `ed139bc` - Feat: implement navigation groups structure for Issue #86
2. `8f352f3` - Doc: add navigation system documentation and tests
