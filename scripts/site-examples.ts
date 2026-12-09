// Builds the generated parts of site/ from the Go CLI (via scripts/site-run) and README.md:
// - <pre data-example="NAME">: the exact stdout of a CLI run (EXAMPLES)
// - <X data-fact="NAME">, <a data-fact-href="NAME">: a rule, number or URL (FACTS)
// - <script type="application/ld+json" data-ld="KIND">: JSON-LD built from the visible page
// - <code data-field="SCHEMA">key</code>: documented top-level keys, checked against real output
// - index.md next to every index.html, and llms-full.txt (the English twins concatenated)
// `node scripts/site-examples.ts --write` rewrites them; without --write it reports drift and exits 1.
// Runs offline (needs Go): recorded iRail responses and a temp store ingested from the Infrabel test fixture.
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { byTag, type Element, find, parse, text, toMarkdown } from "./site-html.ts";

export const BASE = "https://bramvr.github.io/sncb-delay/";
export const REPO = "https://github.com/BramVR/sncb-delay";
const NOW = "2026-12-06T09:00:00+01:00";
const ROOT = fileURLToPath(new URL("../", import.meta.url));
export const SITE_DIR = join(ROOT, "site");

const once = <T>(make: () => T) => {
  let value: T | undefined;
  return () => (value ??= make());
};

// Shown with the repo-relative path; run with the absolute one so any working directory works.
const INGEST_FILE = "test/fixtures/infrabel/monthly-202610.csv";
const ingestArgs = (file: string) => ["ingest", "--month", "2026-10", "--file", file];

const shell = (argv: string[]) => ["sncb-delay", ...argv].map((a) => (/^[\w./:=@+-]+$/.test(a) ? a : `'${a}'`)).join(" ");

// An excerpt keeps only some top-level keys of the JSON the CLI printed, in the order given.
export function pick(json: string, keys: string[]): string {
  const doc = JSON.parse(json) as Record<string, unknown>;
  const missing = keys.filter((k) => !(k in doc));
  if (missing.length) throw new Error(`excerpt keys not in output: ${missing.join(", ")}`);
  return `${JSON.stringify(Object.fromEntries(keys.map((k) => [k, doc[k]])), null, 2)}\n`;
}

// The first train on the ticket: only a check planned on the named booked first train is definite.
const TRAIN = "S32 2567";
const trip1007 = (ticket: string) => ["--date", "2026-10-07", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--train", TRAIN, "--ticket", ticket];
// Each scanned trip is logged with its first train first, so the scan measures it.
const confirmArgs = (date: string) => ["log", "confirm", "--date", date, "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--train", TRAIN];
const SCANNED = ["2026-10-05", "2026-10-06", "2026-10-07"];
const scanArgs = (ticket: string) => ["scan", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-10-05", "--until", "2026-10-07", "--ticket", ticket];

const ACCEPTANCE = ["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--train", TRAIN, "--ticket", "flex"];

// Every CLI run behind the site, in order. cached runs share one store, filled by the first run from the
// October 2026 Infrabel fixture; stdinFrom pipes an earlier run's stdout into `claim`.
type Run = { name: string; argv: string[]; cached?: boolean; stdinFrom?: string };
const RUNS: Run[] = [
  { name: "ingest", argv: ingestArgs(join(ROOT, INGEST_FILE)), cached: true },
  { name: "check1007", argv: ["check", ...trip1007("flex")], cached: true },
  { name: "checkSeason1007", argv: ["check", ...trip1007("season")], cached: true },
  // claim reruns check, so it reads the same store.
  { name: "claim1007", argv: ["claim", "--format", "text"], cached: true, stdinFrom: "check1007" },
  { name: "claimJson1007", argv: ["claim"], cached: true, stdinFrom: "check1007" },
  ...SCANNED.map((date) => ({ name: `confirm-${date}`, argv: confirmArgs(date), cached: true })),
  { name: "scan", argv: scanArgs("flex"), cached: true },
  { name: "scanSeason", argv: scanArgs("season"), cached: true },
  { name: "checkAcceptance", argv: ["check", ...ACCEPTANCE] },
  { name: "claimRefused", argv: ["claim"], stdinFrom: "checkAcceptance" },
  { name: "claimForced", argv: ["claim", "--force"], stdinFrom: "checkAcceptance" },
  { name: "help", argv: ["--help"] },
];

type SiteRun = { runs: Record<string, string>; facts: { ticketTypes: string[]; compensationUrlNl: string; delayCertificateUrl: string } };
const siteRun = once(
  (): SiteRun => JSON.parse(execFileSync("go", ["run", "./scripts/site-run"], { cwd: ROOT, input: JSON.stringify({ now: NOW, runs: RUNS }), encoding: "utf8", stdio: ["pipe", "pipe", "inherit"] })),
);
const out = (name: string) => async () => {
  const stdout = siteRun().runs[name];
  if (stdout === undefined) throw new Error(`site-run printed no run "${name}"`);
  return stdout;
};

const ingested = out("ingest");
const check1007 = out("check1007");
const checkSeason1007 = out("checkSeason1007");
const claim1007 = out("claim1007");
const claimJson1007 = out("claimJson1007");
const scan = out("scan");
const scanSeason = out("scanSeason");
const checkAcceptance = out("checkAcceptance");
const claimRefused = out("claimRefused");
const claimForced = out("claimForced");
const help = out("help");

export const EXAMPLES: Record<string, () => Promise<string>> = {
  help,
  "check-2026-10-07": check1007,
  "check-2026-10-07-excerpt": async () =>
    pick(await check1007(), ["actualArrival", "delayMinutes", "delaySeconds", "certainty", "missedConnections", "trainsTaken"]),
  "check-2026-10-07-route": async () => pick(await check1007(), ["planned", "missedConnections", "fastestAlternative", "fasterIfOnTime", "notes"]),
  "check-2026-10-07-season-compensation": async () => pick(await checkSeason1007(), ["compensation"]),
  "claim-2026-10-07": claim1007,
  "claim-2026-10-07-json": claimJson1007,
  "scan-2026-10-05..07": scan,
  "scan-2026-10-05..07-excerpt": async () => pick(await scan(), ["summary", "days"]),
  "scan-2026-10-05..07-season-frequent": async () => pick(await scanSeason(), ["caveat", "frequentDelays"]),
  "check-2026-12-04-excerpt": async () => pick(await checkAcceptance(), ["actuals", "actualArrival", "delayMinutes", "certainty", "notes"]),
  "claim-refused": claimRefused,
  // The full ingest output also names the local fixture file and temp store; those paths differ per machine.
  "ingest-2026-10-excerpt": async () => pick(await ingested(), ["schema", "dataset", "url", "points", "days", "attribution", "notes"]),
};

type Track = { track: string; thresholdMinutes: number; rate: number; claimDeadline?: string; filingWindow?: { opens: string; closes: string } };

const seasonTracks = once(async () => {
  const check = JSON.parse(await checkSeason1007()) as { query: { date: string; minTransfer: number }; compensation: { tracks: Track[] } };
  const track = (id: string) => {
    const t = check.compensation.tracks.find((x) => x.track === id);
    if (!t) throw new Error(`season check has no ${id} track`);
    return t;
  };
  return { date: check.query.date, minTransfer: check.query.minTransfer, long: track("occasional-long-delay"), frequent: track("frequent-delays") };
});

const frequent = once(async () => (JSON.parse(await scanSeason()) as { frequentDelays: { requiredDelays: number; windowMonths: number } }).frequentDelays);

function monthsBetween(from: string, to: string | undefined): string {
  if (!to || from.slice(8) !== to.slice(8)) throw new Error(`not a whole number of months: ${from} -> ${to}`);
  const months = (d: string) => Number(d.slice(0, 4)) * 12 + Number(d.slice(5, 7));
  return String(months(to) - months(from));
}

const percent = (rate: number) => `${Math.round(rate * 100)}%`;

// Install instructions live in README.md ("## Install and run"); the site repeats its sh blocks verbatim
// and takes the Go version from its "Go X.Y or newer" sentence.
function installSection(): string {
  const section = /## Install and run\n([\s\S]*?)\n## /.exec(readFileSync(join(ROOT, "README.md"), "utf8"))?.[1];
  if (!section) throw new Error("README.md: no ## Install and run section");
  return section;
}

function readmeInstall(index: number): string {
  const block = [...installSection().matchAll(/```sh\n([\s\S]*?)```/g)][index]?.[1];
  if (block === undefined) throw new Error(`README.md: no sh block #${index + 1} under ## Install and run`);
  return block;
}

function goVersion(): string {
  const version = /\bGo (\d+\.\d+) or newer\b/.exec(installSection())?.[1];
  if (!version) throw new Error('README.md: no "Go X.Y or newer" under ## Install and run');
  return version;
}

export const FACTS: Record<string, () => Promise<string>> = {
  "long-threshold": async () => String((await seasonTracks()).long.thresholdMinutes),
  "long-rate": async () => percent((await seasonTracks()).long.rate),
  "claim-months": async () => {
    const t = await seasonTracks();
    return monthsBetween(t.date, t.long.claimDeadline);
  },
  "freq-threshold": async () => String((await seasonTracks()).frequent.thresholdMinutes),
  "freq-rate": async () => percent((await seasonTracks()).frequent.rate),
  "freq-count": async () => String((await frequent()).requiredDelays),
  "freq-window-months": async () => String((await frequent()).windowMonths),
  "filing-opens-months": async () => {
    const t = await seasonTracks();
    return monthsBetween(t.date, t.frequent.filingWindow?.opens);
  },
  "filing-closes-months": async () => {
    const t = await seasonTracks();
    return monthsBetween(t.date, t.frequent.filingWindow?.closes);
  },
  "min-transfer": async () => String((await seasonTracks()).minTransfer),
  "ticket-types": async () => siteRun().facts.ticketTypes.join(", "),
  "compensation-url": async () => siteRun().facts.compensationUrlNl,
  "delay-certificate-url": async () => siteRun().facts.delayCertificateUrl,
  // The French pages of the same NMBS URLs, for the French site page.
  "compensation-url-fr": async () => siteRun().facts.compensationUrlNl.replace("/nl/", "/fr/"),
  "delay-certificate-url-fr": async () => siteRun().facts.delayCertificateUrl.replace("/nl/", "/fr/"),
  install: async () => readmeInstall(0),
  "install-clone": async () => readmeInstall(1),
  "go-version": async () => goVersion(),
  // The commands behind the examples, printed from the same argument lists the examples run.
  "cmd-check-2026-10-07": async () => shell(["check", ...trip1007("flex")]),
  "cmd-check-2026-10-07-season": async () => shell(["check", ...trip1007("season")]),
  "cmd-claim-2026-10-07": async () => `${shell(["check", ...trip1007("flex")])} | ${shell(["claim", "--format", "text"])}`,
  "cmd-claim-2026-10-07-json": async () => `${shell(["check", ...trip1007("flex")])} | ${shell(["claim"])}`,
  "cmd-log-confirm-2026-10-07": async () => shell(confirmArgs("2026-10-07")),
  "cmd-scan-2026-10-05..07": async () => shell(scanArgs("flex")),
  "cmd-scan-2026-10-05..07-season": async () => shell(scanArgs("season")),
  "cmd-check-2026-12-04": async () => shell(["check", ...ACCEPTANCE]),
  "cmd-claim-refused": async () => `${shell(["check", ...ACCEPTANCE])} | ${shell(["claim"])}`,
  "cmd-ingest-2026-10": async () => shell(ingestArgs(INGEST_FILE)),
  "cmd-help": async () => shell(["--help"]),
};

// Real top-level keys per output schema, for <code data-field="SCHEMA">key</code> lists.
const SCHEMA_KEYS: Record<string, () => Promise<string[]>> = {
  "check@1": async () => Object.keys(JSON.parse(await check1007())),
  // A forced claim adds "warning"; the union is every key claim@1 can print.
  "claim@1": async () => [...new Set([...Object.keys(JSON.parse(await claimJson1007())), ...Object.keys(JSON.parse(await claimForced()))])],
  "scan@1": async () => Object.keys(JSON.parse(await scan())),
  "ingest@1": async () => Object.keys(JSON.parse(await ingested())),
};

export const escapeHtml = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

const PRE = /(<pre\b[^>]*\bdata-example="([^"]*)"[^>]*>)([\s\S]*?)(<\/pre>)/g;
const FACT = /(<(\w+)\b[^>]*\bdata-fact="([^"]*)"[^>]*>)([^<]*)(<\/\2>)/g;
const FACT_HREF = /<a\b[^>]*\bdata-fact-href="([^"]*)"[^>]*>/g;
const LD = /(<script type="application\/ld\+json" data-ld="([^"]*)">)([\s\S]*?)(<\/script>)/g;
const FIELD = /<code data-field="([^"]*)">([^<]*)<\/code>/g;

export const pageUrl = (dir: string, file: string) => BASE + relative(dir, dirname(file)).split("\\").join("/").replace(/(.)$/, "$1/");

// Plain text for JSON-LD. "<" never reaches the HTML parser inside <script>.
const ldJson = (value: unknown) => `\n${JSON.stringify(value, null, 2).replace(/</g, "\\u003c")}\n`;

function siblingsAfter(parent: Element, start: Element, stop: (el: Element) => boolean): Element[] {
  const kids = parent.children.filter((c): c is Element => typeof c !== "string");
  const out: Element[] = [];
  for (const el of kids.slice(kids.indexOf(start) + 1)) {
    if (stop(el)) break;
    out.push(el);
  }
  return out;
}

const attr = (doc: Element, tag: string, match: (el: Element) => boolean, name: string) => find(doc, (el) => el.tag === tag && match(el))[0]?.attrs[name];

function buildLd(kind: string, doc: Element, url: string): unknown {
  const context = "https://schema.org";
  switch (kind) {
    case "software":
      return {
        "@context": context,
        "@type": "SoftwareApplication",
        name: "sncb-delay",
        description: attr(doc, "meta", (m) => m.attrs.name === "description", "content"),
        inLanguage: attr(doc, "html", () => true, "lang"),
        url,
        downloadUrl: REPO,
        applicationCategory: "UtilitiesApplication",
        operatingSystem: "macOS, Linux, Windows",
        softwareRequirements: `Go ${goVersion()} or newer to build`,
        license: "https://opensource.org/licenses/MIT",
        isAccessibleForFree: true,
        offers: { "@type": "Offer", price: "0", priceCurrency: "EUR" },
      };
    case "breadcrumbs": {
      const nav = find(doc, (el) => el.tag === "nav" && el.attrs["aria-label"] === "Breadcrumb")[0];
      if (!nav) throw new Error("data-ld=breadcrumbs needs <nav aria-label=\"Breadcrumb\">");
      const items = find(nav, byTag("li")).map((li, i) => {
        const a = find(li, byTag("a"))[0];
        return { "@type": "ListItem", position: i + 1, name: text(li), item: a ? new URL(a.attrs.href ?? "", url).href : url };
      });
      return { "@context": context, "@type": "BreadcrumbList", itemListElement: items };
    }
    case "faq": {
      const section = find(doc, (el) => el.attrs.id === "faq")[0];
      if (!section) throw new Error("data-ld=faq needs an element with id=faq");
      const questions = section.children.filter((c): c is Element => typeof c !== "string" && c.tag === "h3");
      return {
        "@context": context,
        "@type": "FAQPage",
        mainEntity: questions.map((q) => ({
          "@type": "Question",
          name: text(q),
          acceptedAnswer: { "@type": "Answer", text: siblingsAfter(section, q, (el) => /^h[1-3]$/.test(el.tag)).map(text).join(" ") },
        })),
      };
    }
    case "howto": {
      const list = find(doc, (el) => el.tag === "ol" && "data-howto" in el.attrs)[0];
      const section = find(doc, (el) => el.tag === "section" && find(el, (x) => x === list).length > 0 && el.attrs.id !== undefined).at(-1);
      const heading = section && find(section, byTag("h2"))[0];
      if (!list || !heading) throw new Error("data-ld=howto needs an <ol data-howto> inside a <section id> with an <h2>");
      return {
        "@context": context,
        "@type": "HowTo",
        name: text(heading),
        step: find(list, byTag("li")).map((li, i) => {
          // A step reads "<strong>Name.</strong> What to do": the name, then the rest as the step text.
          const name = find(li, byTag("strong"))[0];
          const rest: Element = { ...li, children: li.children.filter((c) => c !== name) };
          return { "@type": "HowToStep", position: i + 1, name: name ? text(name).replace(/[.:]$/, "") : undefined, text: text(rest), url: `${url}#${section.attrs.id}` };
        }),
      };
    }
    default:
      throw new Error(`unknown data-ld kind "${kind}"`);
  }
}

type Problem = string;
type Page = { file: string; url: string; lang: string; html: string };
type Output = { file: string; before: string | null; after: string };

export function htmlFiles(dir: string): string[] {
  const files = readdirSync(dir, { recursive: true, withFileTypes: true })
    .filter((e) => e.isFile() && e.name.endsWith(".html"))
    .map((e) => join(e.parentPath, e.name))
    .sort();
  // The home page first, so llms-full.txt opens with it.
  const home = join(dir, "index.html");
  return [...files.filter((f) => f === home), ...files.filter((f) => f !== home)];
}

async function resolveAll(names: string[], registry: Record<string, () => Promise<string>>, kind: string, problems: Problem[], where: string) {
  const out: Record<string, string> = {};
  for (const name of names) {
    const make = registry[name];
    if (make) out[name] = await make();
    else problems.push(`unknown ${kind} "${name}" in ${where}; known: ${Object.keys(registry).join(", ")}`);
  }
  return out;
}

async function renderPage(dir: string, file: string, html: string, problems: Problem[]): Promise<Page> {
  const where = relative(process.cwd(), file);
  const examples = await resolveAll([...new Set([...html.matchAll(PRE)].map((m) => m[2] as string))], EXAMPLES, "example", problems, where);
  const factNames = [...[...html.matchAll(FACT)].map((m) => m[3] as string), ...[...html.matchAll(FACT_HREF)].map((m) => m[1] as string)];
  const facts = await resolveAll([...new Set(factNames)], FACTS, "fact", problems, where);

  let out = html.replace(PRE, (whole, open: string, name: string, _inner: string, close: string) => (name in examples ? `${open}${escapeHtml(examples[name] as string)}${close}` : whole));
  out = out.replace(FACT, (whole, open: string, _tag: string, name: string, _inner: string, close: string) => (name in facts ? `${open}${escapeHtml(facts[name] as string)}${close}` : whole));
  out = out.replace(FACT_HREF, (tag, name: string) => {
    if (!(name in facts)) return tag;
    if (!/\bhref="[^"]*"/.test(tag)) problems.push(`${where}: data-fact-href="${name}" on a link without href`);
    return tag.replace(/\bhref="[^"]*"/, `href="${escapeHtml(facts[name] as string)}"`);
  });

  for (const [schema, keys] of groupFields(out)) {
    const real = SCHEMA_KEYS[schema];
    if (!real) {
      problems.push(`${where}: unknown data-field schema "${schema}"`);
      continue;
    }
    const want = await real();
    const missing = want.filter((k) => !keys.includes(k));
    const extra = keys.filter((k) => !want.includes(k));
    if (missing.length || extra.length) problems.push(`${where}: ${schema} keys differ from real output (undocumented: ${missing.join(", ") || "none"}; not in output: ${extra.join(", ") || "none"})`);
  }

  const url = pageUrl(dir, file);
  const doc = parse(out);
  out = out.replace(LD, (_whole, open: string, kind: string, _inner: string, close: string) => `${open}${ldJson(buildLd(kind, doc, url))}${close}`);
  return { file, url, lang: attr(doc, "html", () => true, "lang") ?? "", html: out };
}

function groupFields(html: string): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const m of html.matchAll(FIELD)) map.set(m[1] as string, [...(map.get(m[1] as string) ?? []), m[2] as string]);
  return map;
}

function twin(page: Page): string {
  const main = find(parse(page.html), byTag("main"))[0];
  if (!main) throw new Error(`${page.file}: no <main>`);
  const md = toMarkdown(main, (href) => new URL(href, page.url).href);
  return `${md}\n---\n\nHTML version: ${page.url}\n`;
}

export async function build(dir: string): Promise<{ outputs: Output[]; problems: Problem[] }> {
  const problems: Problem[] = [];
  const outputs: Output[] = [];
  const read = (f: string) => {
    try {
      return readFileSync(f, "utf8");
    } catch {
      return null;
    }
  };
  const pages: Page[] = [];
  const documented = new Set<string>();
  for (const file of htmlFiles(dir)) {
    const before = read(file) as string;
    const page = await renderPage(dir, file, before, problems);
    for (const schema of groupFields(page.html).keys()) documented.add(schema);
    pages.push(page);
    outputs.push({ file, before, after: page.html });
    const md = file.replace(/\.html$/, ".md");
    outputs.push({ file: md, before: read(md), after: twin(page) });
  }
  // A schema whose field list vanished entirely would otherwise go unchecked.
  for (const schema of Object.keys(SCHEMA_KEYS)) if (!documented.has(schema)) problems.push(`no page documents the ${schema} fields`);
  const english = pages.filter((p) => p.lang === "en");
  const full = [
    `# sncb-delay: full site text\n\nEvery English page of ${BASE} as Markdown, generated from the HTML. Each page ends with its HTML URL.\n`,
    ...english.map((p) => twin(p)),
  ].join("\n");
  const fullFile = join(dir, "llms-full.txt");
  outputs.push({ file: fullFile, before: read(fullFile), after: full });
  return { outputs, problems };
}

function lineDiff(before: string, after: string): string[] {
  const a = before.split("\n");
  const b = after.split("\n");
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  return [`@@ line ${start + 1}`, ...a.slice(start, endA).map((l) => `- ${l}`), ...b.slice(start, endB).map((l) => `+ ${l}`)];
}

async function cli(argv: string[]): Promise<number> {
  let write = false;
  let dir = SITE_DIR;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--write") write = true;
    else if (argv[i] === "--site" && argv[i + 1]) dir = resolve(argv[++i] as string);
    else {
      console.error(`usage: node scripts/site-examples.ts [--write] [--site DIR] (unknown: ${argv[i]})`);
      return 2;
    }
  }
  const { outputs, problems } = await build(dir);
  const rel = (f: string) => relative(process.cwd(), f);
  for (const p of problems) console.log(p);
  const changed = outputs.filter((o) => o.before !== o.after);
  if (write) {
    for (const o of changed) {
      writeFileSync(o.file, o.after);
      console.log(`wrote ${rel(o.file)}`);
    }
    console.log(`${outputs.length} generated files, ${changed.length} rewritten`);
    return problems.length ? 1 : 0;
  }
  for (const o of changed) console.log(o.before === null ? `--- ${rel(o.file)} is missing` : [`--- ${rel(o.file)}`, ...lineDiff(o.before, o.after)].join("\n"));
  const ok = problems.length === 0 && changed.length === 0;
  console.log(ok ? `${outputs.length} generated files match the CLI output` : "site drifted from its sources; run node scripts/site-examples.ts --write");
  return ok ? 0 : 1;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = await cli(process.argv.slice(2));
}
