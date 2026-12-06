import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Deps } from "../src/cli.ts";
import { connectionsUrl, type FetchLike } from "../src/irail.ts";
import { brusselsToEpoch } from "../src/time.ts";

const dir = new URL("./fixtures/irail/", import.meta.url);
const requests: Record<string, string> = JSON.parse(readFileSync(new URL("requests.json", dir), "utf8"));
const byUrl = new Map(Object.entries(requests).map(([name, url]) => [url, name]));

export const INFRABEL_FIXTURES = new URL("./fixtures/infrabel/", import.meta.url);
export const infrabelFixture = (name: string) => new URL(name, INFRABEL_FIXTURES).pathname;

export type FakeFetch = FetchLike & { calls: { url: string; userAgent: string | undefined }[] };
// Extra responses by URL: a body is streamed in small chunks, like a real download.
export type Served = Record<string, { status: number; body?: string }>;

export function chunked(text: string, size = 997): ReadableStream<Uint8Array> {
  const bytes = new TextEncoder().encode(text);
  return new ReadableStream({
    start(controller) {
      for (let i = 0; i < bytes.length; i += size) controller.enqueue(bytes.subarray(i, i + size));
      controller.close();
    },
  });
}

export function fixtureFetch(served: Served = {}, opts: { irail?: boolean } = {}): FakeFetch {
  const calls: FakeFetch["calls"] = [];
  const fake = async (url: string, init: { headers: Record<string, string> }) => {
    calls.push({ url, userAgent: init.headers["User-Agent"] });
    const extra = served[url];
    if (extra) {
      const body = extra.body ?? "";
      return { status: extra.status, text: async () => body, body: chunked(body) };
    }
    const name = byUrl.get(url);
    if (!name || opts.irail === false) throw new Error(`unmapped iRail request in test: ${url}`);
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

export const tempStore = () => mkdtempSync(join(tmpdir(), "sncb-delay-test-"));

export const ACCEPTANCE = ["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"];

// One synthetic S32 2599 Puurs -> Antwerpen-Berchem, nothing cached, iRail answering with the given
// delay in seconds (0: no realtime). check asks at --dep's instant, which on the autumn change may be the
// other instance of the train's departure.
export const oneTrainArgs = (departure: string) => ["--date", departure.slice(0, 10), "--from", "Puurs", "--to", "Antwerpen-Berchem", "--dep", departure.slice(11, 16)];
export function oneTrainDeps(departure: string, arrival: string, delaySeconds: number): Deps {
  const depMs = Date.parse(departure);
  const end = (station: string, id: string, iso: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(Date.parse(iso) / 1000),
    delay: String(delaySeconds),
    canceled: "0",
    vehicle: "BE.NMBS.S322599",
    vehicleinfo: { shortname: "S32 2599" },
  });
  const connection = {
    departure: end("Puurs", "BE.NMBS.008822715", departure),
    arrival: end("Antwerpen-Berchem", "BE.NMBS.008821121", arrival),
  };
  // The faster-route search asks by station id, at the departure and 30 min before: the same one train.
  const body = { status: 200, body: JSON.stringify({ connection: [connection] }) };
  const served = {
    [connectionsUrl("Puurs", "Antwerpen-Berchem", brusselsToEpoch(departure.slice(0, 10), departure.slice(11, 16)))]: body,
    [connectionsUrl("BE.NMBS.008822715", "BE.NMBS.008821121", depMs)]: body,
    [connectionsUrl("BE.NMBS.008822715", "BE.NMBS.008821121", depMs - 30 * 60_000)]: body,
  };
  return { ...deps(), fetch: fixtureFetch(served, { irail: false }), now: () => Date.parse("2026-12-06T09:00:00+01:00") };
}

// Puurs 01:40 on the autumn change, planned to arrive 01:50+02:00.
export const AUTUMN_NIGHT = oneTrainArgs("2026-10-25T01:40:00+02:00");
export const autumnNightDeps = (delaySeconds: number) => oneTrainDeps("2026-10-25T01:40:00+02:00", "2026-10-25T01:50:00+02:00", delaySeconds);

export function keysDeep(value: unknown): string[] {
  if (Array.isArray(value)) return value.flatMap(keysDeep);
  if (typeof value !== "object" || value === null) return [];
  return Object.entries(value).flatMap(([k, v]) => [k, ...keysDeep(v)]);
}

// One synthetic monthly CSV row (same-day times "HH:MM:SS", null when absent); delays derive from the times.
export type SynthStop = { ptcar: number; name: string; planned: [string | null, string | null]; real: [string | null, string | null] };
const secs = (t: string) => t.split(":").reduce((n, x) => n * 60 + Number(x), 0);
export function monthlyRows(date: string, train: string, relation: string, operator: string, stops: SynthStop[]): string[] {
  return stops.map(({ ptcar, name, planned: [pa, pd], real: [ra, rd] }) => {
    const delay = (p: string | null, r: string | null) => (p && r ? String(secs(r) - secs(p)) : "");
    const d = (t: string | null) => (t ? date : "");
    return [
      date, "1", train, relation, operator, "=", "=", ptcar, name, "",
      d(ra), ra ?? "", d(rd), rd ?? "", d(pa), pa ?? "", pd ?? "", d(pd),
      delay(pa, ra), delay(pd, rd), `${relation}: X -> Y`, "",
    ].join(",");
  });
}
