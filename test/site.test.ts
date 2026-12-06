import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readdirSync, readFileSync, readlinkSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, relative } from "node:path";
import { describe, it } from "node:test";
import { fileURLToPath } from "node:url";
import { BASE, EXAMPLES, FACTS, htmlFiles, pageUrl, SITE_DIR } from "../scripts/site-examples.ts";
import { byTag, type Element, find, parse, text } from "../scripts/site-html.ts";

const SCRIPT = fileURLToPath(new URL("../scripts/site-examples.ts", import.meta.url));
const generate = (...args: string[]) => spawnSync(process.execPath, [SCRIPT, ...args], { encoding: "utf8" });

const pages = htmlFiles(SITE_DIR).map((file) => {
  const html = readFileSync(file, "utf8");
  return { file, html, doc: parse(html), url: pageUrl(SITE_DIR, file), rel: relative(SITE_DIR, file) };
});
const all = (tag: string, match: (el: Element) => boolean = () => true) => (doc: Element) => find(doc, (el) => el.tag === tag && match(el));
const meta = (doc: Element, key: string) => all("meta", (m) => m.attrs.name === key || m.attrs.property === key)(doc)[0]?.attrs.content;
const ids = (doc: Element) => new Set(find(doc, (el) => el.attrs.id !== undefined).map((el) => el.attrs.id as string));

// A URL on the site maps to a file under site/; a directory means its index.html.
function siteFile(url: URL): string | null {
  if (!url.href.startsWith(BASE)) return null;
  const path = join(SITE_DIR, decodeURIComponent(url.pathname.slice(new URL(BASE).pathname.length)));
  return existsSync(path) && statSync(path).isDirectory() ? join(path, "index.html") : path;
}

describe("site", () => {
  it("every generated part matches the CLI output, rules, README and HTML (check mode)", () => {
    const run = generate();
    assert.equal(run.status, 0, run.stdout + run.stderr);
  });

  it("check mode reports an edited example, an unknown name and a wrong schema field", () => {
    const dir = mkdtempSync(join(tmpdir(), "sncb-delay-site-"));
    cpSync(SITE_DIR, dir, { recursive: true, verbatimSymlinks: true });
    const docs = join(dir, "docs", "index.html");
    const html = readFileSync(docs, "utf8");
    writeFileSync(docs, html.replace(/("delayMinutes": )60/, "$161").replace('data-example="help"', 'data-example="no-such-example"'));
    const agents = join(dir, "agents", "index.html");
    writeFileSync(agents, readFileSync(agents, "utf8").replace('<code data-field="check@1">notes</code>', '<code data-field="check@1">remarks</code>'));

    const run = generate("--site", dir);
    assert.equal(run.status, 1);
    assert.match(run.stdout, /--- .*docs\/index\.html/);
    assert.match(run.stdout, /^- +"delayMinutes": 61,\n\+ +"delayMinutes": 60,$/m);
    assert.match(run.stdout, /unknown example "no-such-example"/);
    assert.match(run.stdout, /check@1 keys differ from real output \(undocumented: notes; not in output: remarks\)/);
  });

  it("check mode reports a schema whose field list is gone", () => {
    const dir = mkdtempSync(join(tmpdir(), "sncb-delay-site-"));
    cpSync(SITE_DIR, dir, { recursive: true, verbatimSymlinks: true });
    const agents = join(dir, "agents", "index.html");
    writeFileSync(agents, readFileSync(agents, "utf8").replaceAll('<code data-field="check@1">', "<code>"));

    const run = generate("--site", dir);
    assert.equal(run.status, 1);
    assert.match(run.stdout, /no page documents the check@1 fields/);
  });

  it("every data-example and data-fact name exists", () => {
    for (const { rel, html } of pages) {
      for (const [, name] of html.matchAll(/data-example="([^"]*)"/g)) assert.ok(name && name in EXAMPLES, `${rel}: unknown example ${name}`);
      for (const [, name] of html.matchAll(/data-fact(?:-href)?="([^"]*)"/g)) assert.ok(name && name in FACTS, `${rel}: unknown fact ${name}`);
    }
  });

  it("every link and image on the site resolves, anchors included", () => {
    const idsByFile = new Map(pages.map((p) => [p.file, ids(p.doc)]));
    for (const { rel, doc, url } of pages) {
      const refs = find(doc, (el) => el.attrs.href !== undefined || el.attrs.src !== undefined).map((el) => (el.attrs.href ?? el.attrs.src) as string);
      for (const ref of refs) {
        if (/^(mailto:|data:)/.test(ref) || (/^https?:/.test(ref) && !ref.startsWith(BASE))) continue;
        const target = new URL(ref, url);
        const file = siteFile(target);
        assert.ok(file && existsSync(file), `${rel}: ${ref} does not resolve`);
        if (target.hash) {
          const known = idsByFile.get(file);
          assert.ok(known, `${rel}: ${ref} has an anchor but is not a page`);
          assert.ok(known.has(decodeURIComponent(target.hash.slice(1))), `${rel}: no id for ${ref}`);
        }
      }
    }
  });

  it("absolute site URLs in the text files resolve", () => {
    for (const name of ["llms.txt", "llms-full.txt", "robots.txt", "sitemap.xml", ...pages.map((p) => relative(SITE_DIR, p.file).replace(/\.html$/, ".md"))]) {
      const body = readFileSync(join(SITE_DIR, name), "utf8");
      for (const [href] of body.matchAll(/https:\/\/bramvr\.github\.io\/sncb-delay\/[^\s)"'<>]*/g)) {
        const file = siteFile(new URL(href));
        assert.ok(file && existsSync(file), `${name}: ${href} does not resolve`);
      }
    }
  });

  it("the sitemap lists exactly the pages", () => {
    const sitemap = readFileSync(join(SITE_DIR, "sitemap.xml"), "utf8");
    const locs = [...sitemap.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]).sort();
    assert.deepEqual(locs, pages.map((p) => p.url).sort());
  });

  it("every page has its own title, description, h1, canonical, social tags and Markdown twin", () => {
    const titles = new Set<string>();
    for (const { rel, doc, url } of pages) {
      const title = text(all("title")(doc)[0] ?? "");
      assert.ok(title && !titles.has(title), `${rel}: missing or duplicate <title>`);
      titles.add(title);
      assert.equal(all("h1")(doc).length, 1, `${rel}: one h1`);
      assert.ok(meta(doc, "description"), `${rel}: meta description`);
      assert.equal(all("link", (l) => l.attrs.rel === "canonical")(doc)[0]?.attrs.href, url, `${rel}: canonical`);
      assert.equal(meta(doc, "og:url"), url, `${rel}: og:url`);
      for (const key of ["og:title", "og:description", "og:type", "og:image", "og:image:width", "og:image:height", "og:image:alt", "twitter:card", "theme-color"]) {
        assert.ok(meta(doc, key), `${rel}: ${key}`);
      }
      assert.ok(all("link", (l) => l.attrs.rel === "alternate" && l.attrs.type === "text/markdown" && l.attrs.href === "index.md")(doc).length, `${rel}: markdown alternate`);
      assert.ok(all("main")(doc).length === 1, `${rel}: one <main>`);
    }
  });

  it("the home, Dutch and French pages link each other with hreflang", () => {
    const want = { en: BASE, nl: `${BASE}nl/`, fr: `${BASE}fr/`, "x-default": BASE };
    for (const url of [BASE, `${BASE}nl/`, `${BASE}fr/`]) {
      const page = pages.find((p) => p.url === url);
      assert.ok(page, url);
      const got = Object.fromEntries(all("link", (l) => l.attrs.hreflang !== undefined)(page.doc).map((l) => [l.attrs.hreflang, l.attrs.href]));
      assert.deepEqual(got, want, url);
    }
  });

  it("JSON-LD parses and the FAQ answers match the visible FAQ", () => {
    for (const { rel, doc } of pages) {
      const blocks = all("script", (s) => s.attrs.type === "application/ld+json")(doc).map((s) => JSON.parse(text(s)));
      if (rel !== "index.html") assert.ok(blocks.some((b) => b["@type"] === "BreadcrumbList"), `${rel}: BreadcrumbList`);
      for (const faq of blocks.filter((b) => b["@type"] === "FAQPage")) {
        const section = find(doc, (el) => el.attrs.id === "faq")[0] as Element;
        const headings = all("h3")(section).map(text);
        assert.deepEqual(faq.mainEntity.map((q: { name: string }) => q.name), headings);
        for (const q of faq.mainEntity) assert.ok(text(section).includes(q.acceptedAnswer.text), `${rel}: FAQ answer not visible: ${q.name}`);
      }
    }
    const docs = pages.find((p) => p.rel === join("docs", "index.html"));
    const types = all("script", (s) => s.attrs.type === "application/ld+json")(docs?.doc as Element).map((s) => JSON.parse(text(s))["@type"]);
    assert.deepEqual(types.sort(), ["BreadcrumbList", "FAQPage", "HowTo"]);
  });

  it("makes no external requests: no scripts to run, one local stylesheet, local images", () => {
    for (const { rel, doc } of pages) {
      for (const s of all("script")(doc)) assert.equal(s.attrs.type, "application/ld+json", `${rel}: only JSON-LD scripts`);
      assert.deepEqual(all("iframe")(doc), []);
      const styles = all("link", (l) => l.attrs.rel === "stylesheet")(doc).map((l) => l.attrs.href);
      assert.equal(styles.length, 1, `${rel}: one stylesheet`);
      assert.match(styles[0] as string, /^(\.\.\/)?style\.css$/);
      for (const el of find(doc, (e) => e.attrs.src !== undefined)) assert.doesNotMatch(el.attrs.src as string, /^(https?:)?\/\//, `${rel}: remote src`);
      for (const l of all("link", (x) => x.attrs.rel === "icon")(doc)) assert.match(l.attrs.href as string, /^data:/);
      for (const img of all("img")(doc)) assert.ok(img.attrs.width && img.attrs.height && img.attrs.alt, `${rel}: img needs width, height, alt`);
    }
    const css = readFileSync(join(SITE_DIR, "style.css"), "utf8");
    assert.doesNotMatch(css, /@import|url\(/, "style.css loads nothing");
  });

  it("ships the header and social preview images through the assets link", () => {
    const listing = readdirSync(join(SITE_DIR, "assets"));
    assert.ok(listing.includes("header.png") && listing.includes("social-preview.png"));
    assert.ok(existsSync(join(SITE_DIR, ".nojekyll")));
    // Pages uploads with tar --dereference; check the link stays relative so it survives checkout.
    assert.equal(readlinkSync(join(SITE_DIR, "assets")), "../docs/assets");
  });
});
