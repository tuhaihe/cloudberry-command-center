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

import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  LayoutDashboard,
  Users,
  SquareTerminal,
  Server,
  Puzzle,
  Sun,
  Moon,
} from "lucide-react";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { Separator } from "@/components/ui/separator";
import { Button } from "@/components/ui/button";
import { useTheme } from "@/contexts/ThemeContext";

const navItems = [
  { to: "/", icon: LayoutDashboard, label: "Dashboard", match: [] as string[] },
  { to: "/sessions", icon: Users, label: "Sessions", match: ["/session/"] },
  { to: "/queries", icon: SquareTerminal, label: "Queries", match: ["/query/"] },
  { to: "/hosts", icon: Server, label: "Hosts", match: ["/procfs/"] },
  { to: "/extensions", icon: Puzzle, label: "Extensions", match: [] as string[] },
];

function isActive(pathname: string, item: (typeof navItems)[number]) {
  if (item.to === "/") return pathname === "/";
  return pathname.startsWith(item.to) || item.match.some((m) => pathname.startsWith(m));
}

export default function Layout() {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const { mode, toggle } = useTheme();
  const current = navItems.find((i) => isActive(pathname, i));

  return (
    <SidebarProvider>
      <Sidebar collapsible="icon">
        <SidebarHeader>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton size="lg" onClick={() => navigate("/")} tooltip="Apache Cloudberry Command Center">
                <div className="flex aspect-square size-8 items-center justify-center rounded-lg bg-sidebar-primary text-sidebar-primary-foreground">
                  🐘
                </div>
                <div className="grid flex-1 text-left text-sm leading-tight">
                  <span className="truncate font-semibold">Apache Cloudberry</span>
                  <span className="truncate text-xs text-muted-foreground">Command Center</span>
                </div>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarHeader>
        <SidebarContent>
          <SidebarGroup>
            <SidebarGroupLabel>Monitoring</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                {navItems.map((item) => (
                  <SidebarMenuItem key={item.to}>
                    <SidebarMenuButton asChild isActive={isActive(pathname, item)} tooltip={item.label}>
                      <NavLink to={item.to}>
                        <item.icon />
                        <span>{item.label}</span>
                      </NavLink>
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        </SidebarContent>
        <SidebarFooter>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton onClick={toggle} tooltip="Toggle theme">
                {mode === "dark" ? <Sun /> : <Moon />}
                <span>{mode === "dark" ? "Light mode" : "Dark mode"}</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarFooter>
        <SidebarRail />
      </Sidebar>

      <SidebarInset className="min-w-0">
        <header className="sticky top-0 z-10 flex h-14 shrink-0 items-center gap-2 border-b bg-background px-4">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mr-2 data-[orientation=vertical]:h-4" />
          <span className="text-sm font-medium">{current?.label ?? "Command Center"}</span>
          <div className="ml-auto">
            <Button variant="ghost" size="icon" onClick={toggle} aria-label="Toggle theme">
              {mode === "dark" ? <Sun /> : <Moon />}
            </Button>
          </div>
        </header>
        <main className="flex min-w-0 flex-1 flex-col gap-4 p-4 md:p-6">
          <Outlet />
        </main>
        <footer className="border-t px-6 py-3 text-center text-xs text-muted-foreground">
          Apache Cloudberry Command Center
        </footer>
      </SidebarInset>
    </SidebarProvider>
  );
}
