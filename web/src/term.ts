import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import "@xterm/xterm/css/xterm.css";
import { api } from "./api";
import type { ConState } from "./store";

const FONT = "'Red Hat Mono Variable', ui-monospace, Menlo, monospace";

const theme = {
  background: "#0b141c",
  foreground: "#d5e0e7",
  cursor: "#5ad6c4",
  cursorAccent: "#0b141c",
  selectionBackground: "#24465a",
  black: "#1a2832", red: "#ef7a62", green: "#6fcf97", yellow: "#e6b95a",
  blue: "#6aa7f0", magenta: "#c49af0", cyan: "#5ad6c4", white: "#d5e0e7",
  brightBlack: "#5a7080", brightRed: "#ff9a84", brightGreen: "#93e4b3", brightYellow: "#f3d07f",
  brightBlue: "#92c1f7", brightMagenta: "#d9b9f7", brightCyan: "#8de8da", brightWhite: "#f2f7fa",
};

const enc = new TextEncoder();

/** One xterm instance wired to one server-side console. It lives outside the UI tree so switching tabs never loses the screen. */
export class TermController {
  readonly el = document.createElement("div");
  state: ConState = "connecting";
  private term: Terminal;
  private fit = new FitAddon();
  private ws?: WebSocket;
  private ro?: ResizeObserver;
  private disposed = false;
  private ended = false;
  private tries = 0;

  constructor(readonly id: string, private onState: (s: ConState) => void) {
    this.el.className = "term";
    this.term = new Terminal({
      fontFamily: FONT, fontSize: 13, lineHeight: 1.25, cursorBlink: true,
      scrollback: 5000, theme, allowProposedApi: true,
    });
    this.term.loadAddon(this.fit);
    this.term.loadAddon(new WebLinksAddon());
    this.term.open(this.el);
    this.term.onData((d) => this.send(enc.encode(d)));
    this.term.onResize(({ cols, rows }) => this.sendResize(cols, rows));
    // Glyph sizes are measured at open; measure again once the web font has loaded.
    void document.fonts.load(`13px ${FONT}`).then(() => {
      this.term.options.fontFamily = FONT;
      this.refit();
    });
    this.connect();
  }

  get size() {
    return { cols: this.term.cols, rows: this.term.rows };
  }

  attach(parent: HTMLElement) {
    if (this.el.parentElement !== parent) parent.appendChild(this.el);
    this.ro?.disconnect();
    this.ro = new ResizeObserver(() => this.refit());
    this.ro.observe(parent);
    requestAnimationFrame(() => this.refit());
  }

  refit() {
    if (this.el.clientWidth < 60 || this.el.clientHeight < 40) return; // hidden tab
    try {
      this.fit.fit();
    } catch {
      /* not laid out yet */
    }
  }

  focus() {
    this.term.focus();
  }

  paste(text: string) {
    this.term.paste(text); // bracketed paste: the shell shows it and waits for Enter
    this.term.focus();
  }

  dispose() {
    this.disposed = true;
    this.ro?.disconnect();
    this.ws?.close();
    this.term.dispose();
    this.el.remove();
  }

  private set(s: ConState) {
    this.state = s;
    this.onState(s);
  }

  private send(data: Uint8Array<ArrayBuffer>) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(data);
  }

  private sendResize(cols: number, rows: number) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify({ type: "resize", cols, rows }));
  }

  private connect() {
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(`${proto}//${location.host}/api/consoles/${this.id}/ws`);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      this.tries = 0;
      this.set("live");
      this.term.reset(); // the server replays its scrollback next
      this.sendResize(this.term.cols, this.term.rows);
    };
    ws.onmessage = (e) => {
      if (typeof e.data === "string") {
        try {
          if (JSON.parse(e.data).type === "exit") {
            this.ended = true;
            this.set("ended");
            this.term.write("\r\n\x1b[2m[session ended]\x1b[0m\r\n");
          }
        } catch {
          /* ignore */
        }
      } else {
        this.term.write(new Uint8Array(e.data as ArrayBuffer));
      }
    };
    ws.onclose = () => {
      if (this.disposed || this.ended) return;
      this.set("lost");
      this.retry();
    };
  }

  private retry() {
    const delay = Math.min(1000 * 2 ** this.tries, 10000);
    this.tries++;
    setTimeout(async () => {
      if (this.disposed || this.ended) return;
      if (this.tries >= 3) {
        const list = await api.consoles().catch(() => null);
        if (list && !list.some((c) => c.id === this.id)) {
          this.ended = true;
          this.set("ended");
          return;
        }
      }
      this.connect();
    }, delay);
  }
}
