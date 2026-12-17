import { Marked } from "marked";
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import ini from "highlight.js/lib/languages/ini";
import sql from "highlight.js/lib/languages/sql";
import python from "highlight.js/lib/languages/python";
import yaml from "highlight.js/lib/languages/yaml";
import json from "highlight.js/lib/languages/json";
import nginx from "highlight.js/lib/languages/nginx";
import diff from "highlight.js/lib/languages/diff";

hljs.registerLanguage("bash", bash);
hljs.registerLanguage("ini", ini);
hljs.registerLanguage("sql", sql);
hljs.registerLanguage("python", python);
hljs.registerLanguage("yaml", yaml);
hljs.registerLanguage("json", json);
hljs.registerLanguage("nginx", nginx);
hljs.registerLanguage("diff", diff);

const esc = (s: string) =>
  s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

export const slugify = (s: string) =>
  s.toLowerCase().replace(/`/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");

/** What a heading says about the section, used only to colour its marker. */
export type Kind = "ticket" | "recon" | "naive" | "fail" | "why" | "better" | "prove" | "next" | "docs" | "undo" | "";
export function kindOf(title: string): Kind {
  const t = title.toLowerCase();
  if (/the ticket/.test(t)) return "ticket";
  if (/before you touch/.test(t)) return "recon";
  if (/what goes wrong/.test(t)) return "fail";
  if (/attempt 1|obvious way/.test(t)) return "naive";
  if (/why (these|it) happened|why this happens/.test(t)) return "why";
  if (/attempt 2|better way/.test(t)) return "better";
  if (/prove/.test(t)) return "prove";
  if (/still wrong|next ticket/.test(t)) return "next";
  if (/read more/.test(t)) return "docs";
  if (/^\d*\.?\s*undo/.test(t)) return "undo";
  return "";
}

const PROMPT = /^(local|amd1|amd2)\$ ?(.*)$/;

/** Splits a code block that mixes prompts ("amd1$ ...") into the commands for each machine. */
export function commandsByHost(code: string): Record<string, string> {
  const out: Record<string, string[]> = {};
  let cur: string | null = null;
  for (const line of code.split("\n")) {
    const m = PROMPT.exec(line);
    if (m) {
      cur = m[1];
      (out[cur] ||= []).push(m[2]);
    } else if (cur) {
      out[cur].push(line);
    }
  }
  const res: Record<string, string> = {};
  for (const [k, v] of Object.entries(out)) res[k] = v.join("\n").trimEnd();
  return res;
}

const SHELLISH = new Set(["bash", "sh", "shell", "console", "zsh"]);

function highlight(code: string, lang: string): string {
  const l = SHELLISH.has(lang) ? "bash" : lang;
  const run = (s: string) => (hljs.getLanguage(l) ? hljs.highlight(s, { language: l }).value : esc(s));
  if (l !== "bash") return run(code);
  // Shell blocks: show the machine prompt as a gutter (not selectable), highlight the rest per line.
  return code
    .split("\n")
    .map((line) => {
      const m = PROMPT.exec(line);
      return m
        ? `<span class="ln" data-ps="${m[1]}">${run(m[2])}</span>`
        : `<span class="ln">${run(line)}</span>`;
    })
    .join("\n");
}

const md = new Marked({
  gfm: true,
  renderer: {
    heading(this: any, { tokens, depth }: any) {
      const inner = this.parser.parseInline(tokens);
      const text = tokens.map((t: any) => t.raw ?? "").join("");
      const kind = depth === 2 ? kindOf(text) : "";
      return `<h${depth} id="${slugify(text)}"${kind ? ` data-kind="${kind}"` : ""}>${inner}</h${depth}>\n`;
    },
    code({ text, lang }: any) {
      const l = (lang || "").split(/\s+/)[0].toLowerCase();
      const hosts = SHELLISH.has(l) ? commandsByHost(text) : {};
      const buttons: string[] = [];
      for (const h of Object.keys(hosts)) {
        if (h !== "local") buttons.push(`<button data-act="paste" data-host="${h}">Paste into ${h}</button>`);
      }
      if (SHELLISH.has(l) && Object.keys(hosts).length === 0) {
        buttons.push(`<button data-act="paste" data-host="">Paste into console</button>`);
      }
      buttons.push(`<button data-act="copy">Copy</button>`);
      const encoded = encodeURIComponent(text);
      return (
        `<figure class="code" data-code="${encoded}">` +
        `<figcaption><span>${esc(l || "text")}</span><span class="acts">${buttons.join("")}</span></figcaption>` +
        `<pre><code>${highlight(text, l)}</code></pre></figure>\n`
      );
    },
    link(this: any, { href, title, tokens }: any) {
      const t = title ? ` title="${esc(title)}"` : "";
      return `<a href="${esc(href)}"${t} target="_blank" rel="noopener noreferrer">${this.parser.parseInline(tokens)}</a>`;
    },
    html({ text }: any) {
      return esc(text); // tickets are plain markdown; raw HTML is shown as text, never run
    },
  },
});

// The page header already shows the ticket title, so the file's own "# Title" line is dropped.
const withoutTitle = (src: string) => src.replace(/^\s*# .*\n/, "");

export const renderMarkdown = (src: string): string => md.parse(withoutTitle(src)) as string;

export type OutlineItem = { id: string; text: string; kind: Kind };
export function outline(src: string): OutlineItem[] {
  return (md.lexer(src) as any[])
    .filter((t) => t.type === "heading" && t.depth === 2)
    .map((t) => ({ id: slugify(t.text), text: String(t.text).replace(/`/g, ""), kind: kindOf(t.text) }));
}

/** Text to paste for a button: one machine's commands, or the whole block when it has no prompts. */
export function textFor(code: string, host: string): string {
  if (!host) return code;
  return commandsByHost(code)[host] ?? "";
}
