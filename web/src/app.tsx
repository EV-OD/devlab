import { useEffect, useRef, useState } from "preact/hooks";
import { api, type Ticket } from "./api";
import {
  activeConsole, authMode, authed, consoles, dockOpen, dockWidth, layout, notice, persist,
  progress, route, setStatus, targets, tickets, type ConsoleTab, type Status,
} from "./store";
import { closeConsole, controllers, openConsole, pasteInto, restoreConsoles } from "./consoles";
import { outline, renderMarkdown, textFor, type OutlineItem } from "./markdown";

const readRoute = () => decodeURIComponent(location.hash.replace(/^#\/?/, ""));

export function App() {
  useEffect(() => {
    api.session().then((s) => { authMode.value = s.mode; authed.value = s.authenticated; }).catch(() => (authed.value = false));
    route.value = readRoute();
    const on = () => (route.value = readRoute());
    addEventListener("hashchange", on);
    return () => removeEventListener("hashchange", on);
  }, []);

  useEffect(() => {
    if (authed.value !== true) return;
    api.tickets().then((t) => (tickets.value = t)).catch(() => {});
    api.targets().then((t) => (targets.value = t)).catch(() => {});
    void restoreConsoles();
  }, [authed.value]);

  if (authed.value === null) return <div class="boot" />;
  if (!authed.value) return <Login />;
  return <Desk />;
}

function Login() {
  const [pw, setPw] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e: Event) => {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      await api.login(pw);
      authed.value = true;
    } catch (x) {
      setErr((x as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <main class="login">
      <form onSubmit={submit}>
        <h1>devlab</h1>
        <p>Your ticket queue and the consoles to work it on.</p>
        <label for="pw">Admin password</label>
        <input id="pw" type="password" autocomplete="current-password" autofocus value={pw}
          onInput={(e) => setPw((e.target as HTMLInputElement).value)} />
        {err && <p class="err" role="alert">{err}</p>}
        <button type="submit" disabled={busy || !pw}>{busy ? "Signing in" : "Sign in"}</button>
      </form>
    </main>
  );
}

function Desk() {
  const list = tickets.value;
  const slug = route.value || list[0]?.slug || "";
  const open = dockOpen.value;
  const style = { "--dock-w": `${Math.round(dockWidth.value * 100)}%` } as Record<string, string>;
  return (
    <div class={`desk ${open ? "dock-open" : "dock-closed"}`} style={style}>
      <Rail list={list} slug={slug} />
      <Reader slug={slug} list={list} />
      <Dock />
    </div>
  );
}

const STATUS_LABEL: Record<Status, string> = { open: "Open", doing: "In progress", done: "Done" };

function Rail({ list, slug }: { list: Ticket[]; slug: string }) {
  const [items, setItems] = useState<OutlineItem[]>([]);
  const [current, setCurrent] = useState("");
  useEffect(() => {
    let live = true;
    if (!slug) return;
    api.ticket(slug).then((t) => live && setItems(outline(t.markdown || ""))).catch(() => {});
    return () => { live = false; };
  }, [slug]);
  useEffect(() => {
    const on = (e: Event) => setCurrent((e as CustomEvent<string>).detail);
    addEventListener("lab:section", on);
    return () => removeEventListener("lab:section", on);
  }, []);
  const status = (s: string): Status => progress.value[s] || "open";
  return (
    <nav class="rail" aria-label="Tickets">
      <a class="brand" href="#/">devlab</a>
      <p class="rail-h">Queue</p>
      <ol class="queue">
        {list.map((t) => (
          <li key={t.slug} class={t.slug === slug ? "on" : ""}>
            <a href={`#/${t.slug}`} aria-current={t.slug === slug ? "page" : undefined}>
              <span class={`dot s-${status(t.slug)}`} title={STATUS_LABEL[status(t.slug)]} />
              <span class="num">{t.id}</span>
              <span class="ttl">{t.title}</span>
            </a>
            {t.slug === slug && items.length > 0 && (
              <ul class="steps">
                {items.map((s) => (
                  <li key={s.id} class={s.id === current ? "here" : ""}>
                    <a href={`#/${t.slug}`} data-kind={s.kind}
                      onClick={(e) => { e.preventDefault(); document.getElementById(s.id)?.scrollIntoView({ behavior: "smooth", block: "start" }); }}>
                      {s.text.replace(/^\d+\.\s*/, "")}
                    </a>
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ol>
      {authMode.value === "password" && (
        <button class="signout" onClick={() => api.logout().then(() => (authed.value = false))}>Sign out</button>
      )}
    </nav>
  );
}

function Reader({ slug, list }: { slug: string; list: Ticket[] }) {
  const [t, setT] = useState<Ticket | null>(null);
  const [err, setErr] = useState("");
  const scroller = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLElement>(null);
  const html = t?.markdown ? renderMarkdown(t.markdown) : "";

  useEffect(() => {
    if (!slug) return;
    setT(null);
    setErr("");
    api.ticket(slug).then(setT).catch((e) => setErr(e.message));
    scroller.current?.scrollTo({ top: 0 });
  }, [slug]);

  // Tell the rail which section is on screen.
  useEffect(() => {
    if (!t || !scroller.current || !body.current) return;
    const heads = [...body.current.querySelectorAll<HTMLElement>("h2")];
    const io = new IntersectionObserver(
      (es) => {
        const hit = es.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top)[0];
        if (hit) dispatchEvent(new CustomEvent("lab:section", { detail: hit.target.id }));
      },
      { root: scroller.current, rootMargin: "0px 0px -70% 0px" },
    );
    heads.forEach((h) => io.observe(h));
    return () => io.disconnect();
  }, [t?.slug, html]);

  const onClick = (e: MouseEvent) => {
    const btn = (e.target as HTMLElement).closest<HTMLButtonElement>("button[data-act]");
    if (!btn) return;
    const code = decodeURIComponent(btn.closest<HTMLElement>("figure.code")!.dataset.code || "");
    if (btn.dataset.act === "copy") {
      const host = btn.closest("figure")!.querySelector<HTMLButtonElement>("button[data-host]:not([data-host=''])")?.dataset.host;
      void navigator.clipboard.writeText(host ? textFor(code, host) || code : code);
      const old = btn.textContent;
      btn.textContent = "Copied";
      setTimeout(() => (btn.textContent = old), 1200);
    } else {
      const text = textFor(code, btn.dataset.host || "");
      if (text) void pasteInto(btn.dataset.host || "", text);
    }
  };

  const idx = list.findIndex((x) => x.slug === slug);
  const next = idx >= 0 ? list[idx + 1] : undefined;
  const st = progress.value[slug] || "open";

  return (
    <main class="reader" ref={scroller}>
      {err && <p class="err pad">{err}</p>}
      {!t && !err && <p class="pad muted">Loading ticket</p>}
      {t && (
        <article>
          <header class="ticket-head">
            <p class="ticket-no">Ticket {t.id}</p>
            <h1>{t.title}</h1>
            {t.summary && <p class="lede">{t.summary}</p>}
            <dl class="meta">
              {t.askedBy && (<div><dt>Asked by</dt><dd>{t.askedBy}</dd></div>)}
              {t.runsOn.length > 0 && (
                <div><dt>Runs on</dt><dd>{t.runsOn.map((r) => <span class="chip" key={r}>{r}</span>)}</dd></div>
              )}
              {t.minutes > 0 && (<div><dt>Time</dt><dd>about {t.minutes} min</dd></div>)}
            </dl>
            <div class="status" role="group" aria-label="Ticket status">
              {(Object.keys(STATUS_LABEL) as Status[]).map((s) => (
                <button key={s} class={st === s ? "on" : ""} aria-pressed={st === s} onClick={() => setStatus(slug, s)}>
                  {STATUS_LABEL[s]}
                </button>
              ))}
            </div>
          </header>
          <section class="prose" ref={body} onClick={onClick} dangerouslySetInnerHTML={{ __html: html }} />
          <footer class="ticket-foot">
            {next ? (
              <a href={`#/${next.slug}`}>Next ticket: {next.title}</a>
            ) : (
              <span class="muted">That is the end of the queue so far.</span>
            )}
          </footer>
        </article>
      )}
      {!dockOpen.value && (
        <button class="dock-fab" onClick={() => (dockOpen.value = true)}>Console</button>
      )}
    </main>
  );
}

const DOT: Record<string, string> = { live: "live", connecting: "wait", lost: "lost", ended: "end" };

function Dock() {
  const tabs = consoles.value;
  const active = activeConsole.value;
  const grid = layout.value === "grid";
  const [menu, setMenu] = useState(false);
  const dragging = useRef(false);

  useEffect(() => persist("lab.dockOpen", dockOpen.value), [dockOpen.value]);
  useEffect(() => persist("lab.layout", layout.value), [layout.value]);

  useEffect(() => {
    const move = (e: PointerEvent) => {
      if (!dragging.current) return;
      const w = 1 - e.clientX / innerWidth;
      dockWidth.value = Math.min(0.75, Math.max(0.25, w));
    };
    const up = () => {
      if (dragging.current) persist("lab.dockWidth", dockWidth.value);
      dragging.current = false;
      document.body.classList.remove("resizing");
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
    return () => { removeEventListener("pointermove", move); removeEventListener("pointerup", up); };
  }, []);

  if (!dockOpen.value) return <aside class="dock" hidden />;

  return (
    <aside class="dock" aria-label="Consoles">
      <div class="grip" role="separator" aria-orientation="vertical" onPointerDown={() => { dragging.current = true; document.body.classList.add("resizing"); }} />
      <div class="dock-bar">
        <div class="tabs" role="tablist">
          {tabs.map((c) => (
            <div key={c.id} class={`tab ${c.id === active ? "on" : ""}`} role="presentation">
              <button role="tab" aria-selected={c.id === active} onClick={() => (activeConsole.value = c.id)}>
                <span class={`dot d-${DOT[c.state]}`} title={c.state} />
                {c.target} {c.n}
              </button>
              <button class="x" aria-label={`Close ${c.target} ${c.n}`} onClick={() => closeConsole(c.id)}>×</button>
            </div>
          ))}
          <div class="newwrap">
            <button class="new" aria-haspopup="menu" aria-expanded={menu} onClick={() => setMenu(!menu)}>New console</button>
            {menu && (
              <ul class="menu" role="menu">
                {targets.value.map((t) => (
                  <li key={t}><button role="menuitem" onClick={() => { setMenu(false); void openConsole(t); }}>{t}</button></li>
                ))}
                {targets.value.length === 0 && <li class="muted">No machines configured</li>}
              </ul>
            )}
          </div>
        </div>
        <div class="dock-tools">
          <button class={grid ? "on" : ""} aria-pressed={grid} title="Show every console at once"
            onClick={() => (layout.value = grid ? "tabs" : "grid")}>{grid ? "Grid" : "Tabs"}</button>
          <button onClick={() => (dockOpen.value = false)} aria-label="Hide consoles">Hide</button>
        </div>
      </div>
      {notice.value && <p class="notice" role="alert">{notice.value}</p>}
      <div class={`panes ${grid ? "grid" : "single"}`}>
        {tabs.map((c) => <Pane key={c.id} tab={c} visible={grid || c.id === active} />)}
        {tabs.length === 0 && (
          <div class="empty">
            <p>No console open.</p>
            <div>
              {targets.value.map((t) => <button key={t} onClick={() => void openConsole(t)}>Open {t}</button>)}
            </div>
          </div>
        )}
      </div>
    </aside>
  );
}

function Pane({ tab, visible }: { tab: ConsoleTab; visible: boolean }) {
  const host = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const c = controllers.get(tab.id);
    if (c && host.current) c.attach(host.current);
  }, [tab.id]);
  useEffect(() => {
    if (!visible) return;
    const c = controllers.get(tab.id);
    c?.refit();
    if (tab.id === activeConsole.value) c?.focus();
  }, [visible, tab.id, layout.value]);
  return (
    <section class={`pane ${visible ? "" : "off"} ${tab.id === activeConsole.value ? "cur" : ""}`}
      onPointerDown={() => (activeConsole.value = tab.id)}>
      <header><span class={`dot d-${DOT[tab.state]}`} />{tab.target} {tab.n}
        {tab.state === "lost" && <em> reconnecting</em>}{tab.state === "ended" && <em> ended</em>}
      </header>
      <div class="term-host" ref={host} />
    </section>
  );
}
