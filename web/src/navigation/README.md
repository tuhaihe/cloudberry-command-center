# Navigation System

This directory contains the navigation system for the Apache Cloudberry Command Center Web UI, as outlined in [Issue #86](https://github.com/apache/cloudberry-command-center/issues/86).

## Overview

The navigation system provides a structured, grouped navigation layout that organizes pages by user action rather than by data source. It supports:

- **Navigation groups**: Organize related pages together (Overview, Monitoring, Data, Workload, Advisor, Operations, Admin)
- **Flexible routing**: Easy to add new pages and organize them into groups
- **Active state detection**: Automatically determines which navigation item is active based on the current route
- **Detail page support**: Partial URL matching for detail pages (e.g., `/query/123` selects the Queries item)
- **Planned items**: Pages that are not implemented yet stay visible with a
  `Soon` badge and are disabled, so they cannot be clicked

## Architecture

### Files

- **types.ts**: Type definitions for navigation items and groups
- **config.tsx**: Navigation configuration with the full hierarchy of pages
- **utils.ts**: Utility functions for working with navigation
- **utils.test.ts**: Tests for navigation utility functions
- **index.ts**: Public API exports

### Navigation Hierarchy

```
Overview
  └ Dashboard

Monitoring
  ├ Queries (with detail pages: /query/:ssid/:ccnt)
  ├ Sessions (with detail pages: /session/:sessId)
  ├ Locks
  ├ Hosts (with detail pages: /host/:hostId)
  ├ Errors
  └ Alerts

Data
  ├ Databases & Tables
  ├ Storage
  └ SQL Editor

Workload
  ├ Resources
  └ Workload Rules

Advisor
  ├ Recommendations
  └ Config Advisor

Operations
  ├ Cluster
  ├ Maintenance
  ├ Database Config
  ├ Backups
  ├ PXF
  └ Extensions

Admin
  ├ Users & Roles
  ├ Audit Log
  └ Settings
```

## Usage

### In Components

```typescript
import { getAllNavigationItems, getActiveNavItem } from "../navigation";

// Get all items
const allItems = getAllNavigationItems();

// Find an item by key
const queriesItem = findNavItemByKey("queries");

// Get active item based on current pathname
const activeItem = getActiveNavItem(location.pathname);

// Find an item's group
const group = getNavGroupForItem("queries"); // Returns the "monitoring" group
```

### Adding New Pages

1. Update the navigation config in `config.tsx`:

```typescript
{
  key: "my-page",
  label: "My Page",
  icon: <MyIcon />,
  path: "/my-page",
  planned: true,
}
```

2. Add the page component and route in `App.tsx`.
3. Remove `planned: true` once the page is available. Without the flag the
   item is clickable; with it the sidebar shows a `Soon` badge and the
   menu item is disabled.

The `planned` flag also makes the page's missing route explicit: no click
handler is bound while the page is not implemented.

### Updating Active Page Detection

The `getActiveNavItem()` function supports:

- **Exact matches**: `/queries` → queries item
- **Partial matches**: `/query/123/456` → queries item (for detail pages)
- **Default**: Unknown paths default to dashboard

If you're adding a new detail page, ensure the path pattern matches an existing navigation item path.

## Future Enhancements

The navigation system is designed to support future features outlined in Issue #86:

### Top Bar Items

- **Global Time Range** (#59) — implemented UI slice in the top bar. Presets are
  Live (15 min), 1h, 6h, 24h, 3d, 7d, and a custom range. The selection is stored
  in `timeRange` (custom ranges also use `from`/`to`) and restored from the URL.
  It is shown only where it applies: Dashboard, Hosts trends, Errors, and Queries →
  History (where it drives the `from`/`to` query parameters).
- **Cluster Switcher** (#84) — not yet implemented
- **Alerts Bell** (#60) — not yet implemented
- **AI Assistant** (#85) — not yet implemented
- **User Menu** (#46) — implemented: shows the database role, role tag and Sign out; admin-only Audit Log is available in the Admin group.

Top bar items are enabled through the `topBarItems` configuration and rendered
in the layout's top bar.

### Related Issues

- #58: Cluster health page
- #59: Global time range selector
- #60: Alerts feature
- #61: Locks page
- #62: Storage page
- #63: Databases & Tables page
- #64: Configuration page
- #65: SQL Editor
- #66: Plan replay
- #69: CSS/styling improvements
- #74: PXF page
- #75: Backups page
- #77: Cluster expand/shrink actions
- #78: Config Advisor
- #79: Workload management
- #80: Recommendations
- #81: Automatic diagnosis
- #82: Cluster recover/rebalance actions
- #83: Backups page
- #84: Cluster switcher
- #85: AI assistant
- #87: Extensions/Components page

## Implementation Notes

### Page Transition

When implementing new pages:

1. Create the page component in `pages/`
2. Add it to the navigation config with an appropriate group
3. Add the route to `App.tsx`
4. The Layout component will automatically:
   - Show the new item in the sidebar
   - Highlight it when that page is active
   - Maintain consistent styling and behavior

### Detail Pages

Detail pages (like query details, session details) don't appear in the navigation menu directly. Instead:

1. They share the same path prefix as their parent item
2. The active state detection finds the parent item
3. They should open in a drawer (see Issue #86 - Detail Drawers)

Example: Query details at `/query/123/456` will highlight "Queries" in the sidebar.

## Testing

Run navigation utility tests:

```typescript
import { runAllNavigationTests } from "./navigation/utils.test";

runAllNavigationTests(); // Returns true if all tests pass
```

## Design Principles (from Issue #86)

1. **Group by user action**: Pages organized by what users want to do, not where data comes from
2. **Limited scope**: 6–7 top-level groups with at most 5–6 items each
3. **Clear hierarchy**: Detail pages open from lists, not in navigation
4. **Shared features**: Common features (time range, alerts, etc.) go in top bar
