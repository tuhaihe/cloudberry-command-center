// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.


/**
 * Core HTTP helpers for the Command Center JSON REST API.
 *
 * All endpoints are relative to the current origin (same-origin requests).
 * During development, Vite proxies /api/* to the Go backend.
 */

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export interface RequestOptions {
  /** Abort the request, e.g. when a newer request supersedes it. */
  signal?: AbortSignal;
}

/** True when `err` comes from an aborted request. */
export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException
    ? err.name === "AbortError"
    : err instanceof Error && err.name === "AbortError";
}

/** Encode one value for use as a single URL path segment. */
export function encodePathSegment(value: string | number): string {
  return encodeURIComponent(String(value));
}

async function readBody(resp: Response): Promise<unknown> {
  if (resp.status === 204 || resp.status === 205) return undefined;
  const text = await resp.text();
  if (text.trim() === "") return undefined;
  return JSON.parse(text) as unknown;
}

/** Fetch, and turn an error response into an ApiError with the server's message. */
export async function fetchOk(url: string, init?: RequestInit): Promise<Response> {
  const resp = await fetch(url, init);
  if (!resp.ok) {
    if (resp.status === 401 && !url.startsWith("/api/auth/")) {
      window.dispatchEvent(new Event("cc:unauthorized"));
    }
    let msg = resp.statusText || `HTTP ${resp.status}`;
    try {
      const body = (await readBody(resp)) as { error?: string } | undefined;
      if (body?.error) msg = body.error;
    } catch {
      // ignore parse errors
    }
    throw new ApiError(resp.status, msg);
  }
  return resp;
}

export async function request<T>(url: string, init?: RequestInit): Promise<T> {
  return (await readBody(await fetchOk(url, init))) as T;
}

export function get<T>(url: string, options: RequestOptions = {}): Promise<T> {
  return request<T>(url, { signal: options.signal });
}

export function post<T>(url: string, body: unknown, options: RequestOptions = {}): Promise<T> {
  return request<T>(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    signal: options.signal,
  });
}

export function isNotFound(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404;
}
