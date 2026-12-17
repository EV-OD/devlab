import { authed } from "./store";

export type Ticket = {
  id: string;
  slug: string;
  title: string;
  summary: string;
  runsOn: string[];
  askedBy: string;
  minutes: number;
  markdown?: string;
};

export type ConsoleInfo = { id: string; target: string; created: string; alive: boolean };

async function req<T>(method: string, url: string, body?: unknown): Promise<T> {
  const r = await fetch(url, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await r.json().catch(() => ({}));
  if (r.status === 401 && url !== "/api/login") authed.value = false;
  if (!r.ok) throw new Error((data as { error?: string }).error || r.statusText);
  return data as T;
}

export const api = {
  session: () => req<{ authenticated: boolean; mode: string }>("GET", "/api/session"),
  login: (password: string) => req<{ ok: true }>("POST", "/api/login", { password }),
  logout: () => req<{ ok: true }>("POST", "/api/logout", {}),
  tickets: () => req<Ticket[]>("GET", "/api/tickets"),
  ticket: (slug: string) => req<Ticket>("GET", `/api/tickets/${encodeURIComponent(slug)}`),
  targets: () => req<string[]>("GET", "/api/targets"),
  consoles: () => req<ConsoleInfo[]>("GET", "/api/consoles"),
  openConsole: (target: string, cols: number, rows: number) =>
    req<ConsoleInfo>("POST", "/api/consoles", { target, cols, rows }),
  closeConsole: (id: string) => req<{ ok: true }>("DELETE", `/api/consoles/${id}`),
};
