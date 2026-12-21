import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { createMarkdownRenderer } from "vitepress";

export interface BrokenLink {
  page: string;
  link: string;
  reason: "missing-page" | "missing-anchor";
}

const SKIPPED_DIRS = new Set([".vitepress", "node_modules", "public", "superpowers"]);
const SKIPPED_FILES = new Set(["GUIDELINES.md"]);
const EXTERNAL = /^[a-z][a-z0-9+.-]*:/i;

export function listPages(root: string, dir = root): string[] {
  const pages: string[] = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) {
      if (!SKIPPED_DIRS.has(name)) {
        pages.push(...listPages(root, full));
      }
    } else if (name.endsWith(".md") && !SKIPPED_FILES.has(name)) {
      pages.push(relative(root, full));
    }
  }
  return pages.sort();
}

// Link targets outside code fences and inline code, which show example markdown that is not a link.
export function extractLinks(source: string): string[] {
  const text = source.replace(/^(```|~~~)[^\n]*\n[\s\S]*?^\1[^\n]*$/gm, "").replace(/`[^`\n]*`/g, "");
  return [...text.matchAll(/\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)/g)].map((m) => m[1]);
}

// The rendered page is the source of truth for ids: VitePress slugs headings and honours {#custom} ids itself.
export async function pageIds(render: (source: string) => string, source: string): Promise<Set<string>> {
  return new Set([...render(source).matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]));
}

function resolvePage(root: string, from: string, path: string): string | null {
  const base = path.startsWith("/") ? root : dirname(resolve(root, from));
  const target = resolve(base, path.replace(/^\//, "")).replace(/\.md$/, "");
  for (const candidate of [`${target}.md`, join(target, "index.md")]) {
    if (existsSync(candidate)) {
      return relative(root, candidate);
    }
  }
  return null;
}

export async function checkAnchors(root: string): Promise<BrokenLink[]> {
  const md = await createMarkdownRenderer(root, {}, "/");
  const render = (source: string) => md.render(source, {});
  const sources = new Map(listPages(root).map((page) => [page, readFileSync(join(root, page), "utf8")]));
  const ids = new Map<string, Set<string>>();
  for (const [page, source] of sources) {
    ids.set(page, await pageIds(render, source));
  }

  const broken: BrokenLink[] = [];
  for (const [page, source] of sources) {
    for (const link of extractLinks(source)) {
      if (EXTERNAL.test(link) || link.startsWith("//")) {
        continue;
      }
      const [path, anchor] = link.split("#");
      const target = path === "" ? page : resolvePage(root, page, path);
      if (target === null) {
        // Links to non-page files (images, assets) are not this checker's concern.
        if (/\.[a-z0-9]+$/i.test(path) && !path.endsWith(".md")) {
          continue;
        }
        broken.push({ page, link, reason: "missing-page" });
      } else if (anchor && !ids.get(target)?.has(decodeURIComponent(anchor))) {
        broken.push({ page, link, reason: "missing-anchor" });
      }
    }
  }
  return broken;
}

if (import.meta.main) {
  const broken = await checkAnchors(resolve(import.meta.dir, ".."));
  for (const b of broken) {
    console.error(`${b.page}: ${b.link} (${b.reason})`);
  }
  if (broken.length > 0) {
    console.error(`${broken.length} broken internal link(s)`);
    process.exit(1);
  }
}
