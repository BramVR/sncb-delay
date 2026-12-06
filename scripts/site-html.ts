// A small HTML reader for the site's own pages: a tree, its plain text, and a Markdown rendering.
// It covers only the tags the site uses and throws on any other, so a new tag needs a rule here.

export type Node = { tag: string; attrs: Record<string, string>; children: Node[] } | string;
export type Element = Exclude<Node, string>;

const VOID = new Set(["img", "br", "meta", "link", "hr", "!doctype"]);
const ENTITIES: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " " };

export function decode(text: string): string {
  return text.replace(/&(#x[0-9a-f]+|#\d+|\w+);/gi, (whole, name: string) => {
    if (name[0] === "#") return String.fromCodePoint(name[1] === "x" || name[1] === "X" ? parseInt(name.slice(2), 16) : Number(name.slice(1)));
    const ch = ENTITIES[name];
    if (ch === undefined) throw new Error(`unsupported HTML entity ${whole}`);
    return ch;
  });
}

const TOKEN = /<!--[\s\S]*?-->|<(\/?)([a-zA-Z!][\w-]*)((?:\s+[^\s=>]+(?:="[^"]*")?)*)\s*\/?>|[^<]+/g;
const ATTR = /([^\s=]+)(?:="([^"]*)")?/g;

export function parse(html: string): Element {
  const root: Element = { tag: "#root", attrs: {}, children: [] };
  const stack: Element[] = [root];
  for (const m of html.matchAll(TOKEN)) {
    const top = stack[stack.length - 1] as Element;
    if (m[0].startsWith("<!--")) continue;
    if (m[2] === undefined) {
      top.children.push(m[0]);
      continue;
    }
    const tag = m[2].toLowerCase();
    if (m[1]) {
      if (top.tag !== tag) throw new Error(`unbalanced </${tag}>, open <${top.tag}>`);
      stack.pop();
      continue;
    }
    const attrs: Record<string, string> = {};
    for (const a of (m[3] ?? "").matchAll(ATTR)) attrs[(a[1] as string).toLowerCase()] = decode(a[2] ?? "");
    const el: Element = { tag, attrs, children: [] };
    top.children.push(el);
    if (!VOID.has(tag)) stack.push(el);
  }
  if (stack.length !== 1) throw new Error(`unclosed <${(stack[stack.length - 1] as Element).tag}>`);
  return root;
}

export function find(node: Node, match: (el: Element) => boolean): Element[] {
  if (typeof node === "string") return [];
  return [...(match(node) ? [node] : []), ...node.children.flatMap((c) => find(c, match))];
}

export const byTag = (tag: string) => (el: Element) => el.tag === tag;

// Visible text with whitespace collapsed, as a reader (or a crawler) sees it.
export function text(node: Node): string {
  const raw = (n: Node): string => (typeof n === "string" ? decode(n) : n.tag === "br" ? " " : n.children.map(raw).join(""));
  return raw(node).replace(/\s+/g, " ").trim();
}

function preText(node: Node): string {
  return typeof node === "string" ? decode(node) : node.children.map(preText).join("");
}

const BLOCK_CONTAINERS = new Set(["#root", "main", "section", "div", "header", "footer", "nav", "article", "aside", "figure"]);
const INLINE = new Set(["a", "code", "strong", "em", "span", "br", "img", "abbr", "kbd", "time", "small", "figcaption"]);

export function toMarkdown(main: Element, absolute: (href: string) => string): string {
  const inline = (n: Node): string => {
    if (typeof n === "string") return decode(n).replace(/\s+/g, " ");
    const inner = () => n.children.map(inline).join("");
    switch (n.tag) {
      case "a":
        return `[${inner().trim()}](${absolute(n.attrs.href ?? "")})`;
      case "code":
        return `\`${preText(n)}\``;
      case "strong":
        return `**${inner().trim()}**`;
      case "em":
        return `*${inner().trim()}*`;
      case "br":
        return "\n";
      case "img":
        return `![${n.attrs.alt ?? ""}](${absolute(n.attrs.src ?? "")})`;
      case "span":
      case "abbr":
      case "kbd":
      case "time":
      case "small":
      case "figcaption":
        return inner();
      default:
        throw new Error(`markdown: <${n.tag}> is not allowed inline`);
    }
  };
  const line = (nodes: Node[]) => nodes.map(inline).join("").replace(/[ \t]+/g, " ").replace(/ *\n */g, "\n").trim();

  const list = (el: Element, pad: string): string[] =>
    el.children
      .filter((c): c is Element => typeof c !== "string")
      .flatMap((li, i) => {
        if (li.tag !== "li") throw new Error(`markdown: <${li.tag}> inside <${el.tag}>`);
        const marker = el.tag === "ol" ? `${i + 1}.` : "-";
        // An item holding blocks (a heading, paragraphs) renders them, indented under the marker.
        if (li.children.some((c) => typeof c !== "string" && !INLINE.has(c.tag) && c.tag !== "ul" && c.tag !== "ol")) {
          const indent = `\n${pad}${" ".repeat(marker.length + 1)}`;
          return [`${pad}${marker} ${blocks(li).join("\n\n").replace(/\n/g, indent)}`];
        }
        const nested = li.children.filter((c): c is Element => typeof c !== "string" && (c.tag === "ul" || c.tag === "ol"));
        const own = li.children.filter((c) => typeof c === "string" || (c.tag !== "ul" && c.tag !== "ol"));
        return [`${pad}${marker} ${line(own)}`, ...nested.flatMap((n) => list(n, pad + " ".repeat(marker.length + 1)))];
      });

  const table = (el: Element): string => {
    const rows = find(el, byTag("tr")).map((tr) => tr.children.filter((c): c is Element => typeof c !== "string").map((cell) => line(cell.children).replace(/\|/g, "\\|")));
    const [head, ...body] = rows;
    if (!head) return "";
    return [`| ${head.join(" | ")} |`, `| ${head.map(() => "---").join(" | ")} |`, ...body.map((r) => `| ${r.join(" | ")} |`)].join("\n");
  };

  const blocks = (el: Element): string[] =>
    el.children.flatMap((n): string[] => {
      if (typeof n === "string") {
        if (n.trim()) throw new Error(`markdown: loose text in <${el.tag}>: ${n.trim().slice(0, 40)}`);
        return [];
      }
      // Page furniture that only helps on the HTML page (a table of contents) opts out.
      if (n.attrs["aria-hidden"] === "true" || "data-md-skip" in n.attrs) return [];
      const h = /^h([1-4])$/.exec(n.tag);
      if (h) return [`${"#".repeat(Number(h[1]))} ${line(n.children)}`];
      if (BLOCK_CONTAINERS.has(n.tag)) return blocks(n);
      switch (n.tag) {
        case "p":
          return [line(n.children)];
        case "ul":
        case "ol":
          return [list(n, "").join("\n")];
        case "pre":
          return [`\`\`\`${n.attrs["data-lang"] ?? ""}\n${preText(n).replace(/\n$/, "")}\n\`\`\``];
        case "table":
          return [table(n)];
        case "details": {
          const summary = n.children.find((c): c is Element => typeof c !== "string" && c.tag === "summary");
          const rest: Element = { ...n, children: n.children.filter((c) => c !== summary) };
          return [...(summary ? [`**${line(summary.children)}**`] : []), ...blocks(rest)];
        }
        case "blockquote":
          return blocks(n).map((b) => b.replace(/^/gm, "> "));
        default:
          if (INLINE.has(n.tag)) return [line([n])];
          throw new Error(`markdown: <${n.tag}> is not supported`);
      }
    });

  // Trailing spaces only come from indenting blank lines inside list items.
  return `${blocks(main).filter(Boolean).join("\n\n").replace(/[ \t]+$/gm, "")}\n`;
}
