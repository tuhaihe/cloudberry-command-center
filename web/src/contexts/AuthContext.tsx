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

import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import {
  getAuthMe,
  loginUser,
  logoutUser,
  type AuthProviderInfo,
  type AuthStatusResponse,
  type AuthUser,
} from "../api/client";

/** Why the login page is shown, when it is not the first visit. */
export type LoginNotice = "ended" | "signed-out" | null;

interface AuthContextValue {
  loading: boolean;
  enabled: boolean;
  user: AuthUser | null;
  /** Set when the auth state could not be read (for example, the server is down). */
  error: Error | null;
  databaseLogin: boolean;
  providers: AuthProviderInfo[];
  notice: LoginNotice;
  /** Error code of a single sign-on that failed. */
  ssoError: string | null;
  retry: () => void;
  login: (username: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

interface AuthProviderProps {
  children: ReactNode;
  /** Error code that the server added to the address after a failed single sign-on. */
  initialSsoError?: string | null;
}

export function AuthProvider({ children, initialSsoError = null }: AuthProviderProps) {
  const [loading, setLoading] = useState(true);
  const [enabled, setEnabled] = useState(false);
  const [user, setUser] = useState<AuthUser | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [databaseLogin, setDatabaseLogin] = useState(true);
  const [providers, setProviders] = useState<AuthProviderInfo[]>([]);
  const [notice, setNotice] = useState<LoginNotice>(null);
  const [ssoError, setSsoError] = useState(initialSsoError);

  const applyStatus = useCallback((status: AuthStatusResponse) => {
    setEnabled(status.enabled);
    setUser(status.authenticated ? (status.user ?? null) : null);
    setDatabaseLogin(status.databaseLogin);
    setProviders(status.providers);
    if (status.authenticated) {
      setNotice(null);
      setSsoError(null);
    }
  }, []);

  useEffect(() => {
    let active = true;
    setLoading(true);
    getAuthMe()
      .then((response) => {
        if (!active) return;
        setError(null);
        applyStatus(response);
      })
      .catch((err: unknown) => {
        if (!active) return;
        // Without this the app would look like auth is off and every page
        // would fail on its own; show one clear error instead.
        setError(err instanceof Error ? err : new Error(String(err)));
        setUser(null);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [applyStatus, attempt]);

  const retry = useCallback(() => setAttempt((n) => n + 1), []);

  useEffect(() => {
    const onUnauthorized = () => {
      setEnabled(true);
      setUser(null);
      // A request that was still running at sign-out must not change the text.
      setNotice((current) => current ?? "ended");
    };
    window.addEventListener("cc:unauthorized", onUnauthorized);
    return () => window.removeEventListener("cc:unauthorized", onUnauthorized);
  }, []);

  const login = useCallback(async (username: string, password: string) => {
    applyStatus(await loginUser(username, password));
  }, [applyStatus]);

  const logout = useCallback(async () => {
    await logoutUser();
    setNotice("signed-out");
    setUser(null);
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({ loading, enabled, user, error, databaseLogin, providers, notice, ssoError, retry, login, logout }),
    [databaseLogin, enabled, error, loading, login, logout, notice, providers, retry, ssoError, user],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error("useAuth must be used inside AuthProvider");
  }
  return context;
}
