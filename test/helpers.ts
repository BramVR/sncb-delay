import { readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Deps } from "../src/cli.ts";
import type { FetchLike } from "../src/irail.ts";

const dir = new URL("./fixtures/irail/", import.meta.url);
const requests: Record<string, string> = JSON.parse(readFileSync(new URL("requests.json", dir), "utf8"));
const byUrl = new Map(Object.entries(requests).map(([name, url]) => [url, name]));

export type FakeFetch = FetchLike & { calls: { url: string; userAgent: string | undefined }[] };

export function fixtureFetch(): FakeFetch {
  const calls: FakeFetch["calls"] = [];
  const fake = async (url: string, init: { headers: Record<string, string> }) => {
    calls.push({ url, userAgent: init.headers["User-Agent"] });
    const name = byUrl.get(url);
    if (!name) throw new Error(`unmapped iRail request in test: ${url}`);
    const text = readFileSync(new URL(`${name}.json`, dir), "utf8");
    return { status: 200, text: async () => text };
  };
  return Object.assign(fake, { calls });
}

export function deps(inputs: Record<string, string> = {}): Deps & { fetch: FakeFetch } {
  return {
    fetch: fixtureFetch(),
    minIntervalMs: 0,
    // Never the machine's real store: a path that does not exist reads as "nothing cached".
    storeDir: join(tmpdir(), `sncb-delay-test-none-${process.pid}`),
    readInput: async (path) => {
      const text = inputs[path];
      if (text === undefined) throw new Error(`no test input for ${path}`);
      return text;
    },
  };
}

export const ACCEPTANCE = ["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"];

export function keysDeep(value: unknown): string[] {
  if (Array.isArray(value)) return value.flatMap(keysDeep);
  if (typeof value !== "object" || value === null) return [];
  return Object.entries(value).flatMap(([k, v]) => [k, ...keysDeep(v)]);
}
