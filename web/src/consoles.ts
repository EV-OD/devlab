import { api } from "./api";
import { TermController } from "./term";
import { activeConsole, consoles, dockOpen, notice, targets, type ConState } from "./store";

export const controllers = new Map<string, TermController>();

function track(id: string, target: string): TermController {
  const existing = controllers.get(id);
  if (existing) return existing;
  const n = Math.max(0, ...consoles.value.filter((c) => c.target === target).map((c) => c.n)) + 1;
  const ctl = new TermController(id, (state: ConState) => {
    consoles.value = consoles.value.map((c) => (c.id === id ? { ...c, state } : c));
  });
  controllers.set(id, ctl);
  consoles.value = [...consoles.value, { id, target, n, state: "connecting" }];
  return ctl;
}

export async function openConsole(target: string): Promise<string | null> {
  try {
    const info = await api.openConsole(target, 110, 32);
    track(info.id, info.target);
    activeConsole.value = info.id;
    dockOpen.value = true;
    notice.value = "";
    return info.id;
  } catch (e) {
    notice.value = (e as Error).message;
    dockOpen.value = true;
    return null;
  }
}

export async function closeConsole(id: string) {
  await api.closeConsole(id).catch(() => {});
  controllers.get(id)?.dispose();
  controllers.delete(id);
  const rest = consoles.value.filter((c) => c.id !== id);
  consoles.value = rest;
  if (activeConsole.value === id) activeConsole.value = rest.length ? rest[rest.length - 1].id : null;
}

/** After a page reload, reattach to the consoles the server kept alive. */
export async function restoreConsoles() {
  const list = await api.consoles().catch(() => []);
  for (const c of list.filter((c) => c.alive)) track(c.id, c.target);
  if (!activeConsole.value && consoles.value.length) activeConsole.value = consoles.value[0].id;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/**
 * Pastes text into a console on the given machine, opening one if needed.
 * It is pasted, not run: the shell shows the text and waits for you to press Enter.
 */
export async function pasteInto(host: string, text: string) {
  dockOpen.value = true;
  const all = consoles.value;
  const active = all.find((c) => c.id === activeConsole.value);
  let tab = active && (!host || active.target === host) ? active : undefined;
  if (!tab && host) tab = [...all].reverse().find((c) => c.target === host && c.state !== "ended");
  if (!tab && !host) tab = [...all].reverse().find((c) => c.state !== "ended");
  let id = tab?.id ?? null;
  if (!id) {
    const target = host || targets.value[0];
    if (!target) {
      notice.value = "No machine to open a console on.";
      return;
    }
    id = await openConsole(target);
    if (!id) return;
  }
  const ctl = controllers.get(id);
  if (!ctl) return;
  for (let i = 0; i < 40 && ctl.state !== "live"; i++) await sleep(150);
  activeConsole.value = id;
  await sleep(60);
  ctl.paste(text);
}
