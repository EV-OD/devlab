import { signal } from "@preact/signals";
import type { Ticket } from "./api";

export type Status = "open" | "doing" | "done";
export type ConState = "connecting" | "live" | "lost" | "ended";
export type ConsoleTab = { id: string; target: string; n: number; state: ConState };
export type Layout = "tabs" | "grid";

const load = <T,>(key: string, def: T): T => {
  try {
    const v = localStorage.getItem(key);
    return v ? (JSON.parse(v) as T) : def;
  } catch {
    return def;
  }
};
export const persist = (key: string, v: unknown) => localStorage.setItem(key, JSON.stringify(v));

export const authed = signal<boolean | null>(null);
export const authMode = signal<string>("password");
export const tickets = signal<Ticket[]>([]);
export const targets = signal<string[]>([]);
export const route = signal<string>("");

export const progress = signal<Record<string, Status>>(load("lab.progress", {}));
export const setStatus = (slug: string, s: Status) => {
  progress.value = { ...progress.value, [slug]: s };
  persist("lab.progress", progress.value);
};

export const consoles = signal<ConsoleTab[]>([]);
export const activeConsole = signal<string | null>(null);
export const dockOpen = signal<boolean>(load("lab.dockOpen", true));
export const dockWidth = signal<number>(load("lab.dockWidth", 0.46));
export const layout = signal<Layout>(load("lab.layout", "tabs"));
export const notice = signal<string>("");
