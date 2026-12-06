// Records raw iRail responses for the offline tests. Usage: node scripts/record-fixtures.ts [name...]
import { existsSync, readFileSync } from "node:fs";
import { mkdir, writeFile } from "node:fs/promises";
import { connectionsUrl, USER_AGENT } from "../src/irail.ts";
import { brusselsToEpoch } from "../src/time.ts";

const BERCHEM = "BE.NMBS.008821121";
const TURNHOUT = "BE.NMBS.008821907";
const PUURS = "BE.NMBS.008822715";

const queries: { name: string; from: string; to: string; date: string; time: string }[] = [
  { name: "puurs-turnhout-2026-12-04-1706", from: "Puurs", to: "Turnhout", date: "2026-12-04", time: "17:06" },
  { name: "puurs-turnhout-2026-12-04-1636", from: PUURS, to: TURNHOUT, date: "2026-12-04", time: "16:36" },
  { name: "berchem-turnhout-2026-12-04-1714", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "17:14" },
  { name: "berchem-turnhout-2026-12-04-1729", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "17:29" },
  { name: "berchem-turnhout-2026-12-04-1739", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "17:39" },
  { name: "berchem-turnhout-2026-12-04-1744", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "17:44" },
  { name: "berchem-turnhout-2026-12-04-1759", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "17:59" },
  { name: "berchem-turnhout-2026-12-04-1809", from: BERCHEM, to: TURNHOUT, date: "2026-12-04", time: "18:09" },
  { name: "puurs-id-turnhout-2026-12-04-1706", from: PUURS, to: TURNHOUT, date: "2026-12-04", time: "17:06" },
  { name: "puurs-turnhout-2026-12-04-1710", from: "Puurs", to: "Turnhout", date: "2026-12-04", time: "17:10" },
  { name: "puurs-turnhout-2026-12-06-0906", from: "Puurs", to: "Turnhout", date: "2026-12-06", time: "09:06" },
  { name: "puurs-turnhout-2026-12-06-0836", from: PUURS, to: TURNHOUT, date: "2026-12-06", time: "08:36" },
  { name: "berchem-turnhout-2026-12-06-0915", from: BERCHEM, to: TURNHOUT, date: "2026-12-06", time: "09:15" },
  { name: "puurs-id-turnhout-2026-12-06-0906", from: PUURS, to: TURNHOUT, date: "2026-12-06", time: "09:06" },
  { name: "berchem-turnhout-2026-12-06-0945", from: BERCHEM, to: TURNHOUT, date: "2026-12-06", time: "09:45" },
  // Past dates with Infrabel fixtures: iRail only supplies the timetable itinerary there.
  { name: "puurs-turnhout-2026-09-15-1706", from: "Puurs", to: "Turnhout", date: "2026-09-15", time: "17:06" },
  { name: "puurs-turnhout-2026-10-05-1706", from: "Puurs", to: "Turnhout", date: "2026-10-05", time: "17:06" },
  { name: "puurs-turnhout-2026-10-06-1706", from: "Puurs", to: "Turnhout", date: "2026-10-06", time: "17:06" },
  { name: "puurs-turnhout-2026-10-07-1706", from: "Puurs", to: "Turnhout", date: "2026-10-07", time: "17:06" },
  { name: "puurs-turnhout-2026-10-10-1706", from: "Puurs", to: "Turnhout", date: "2026-10-10", time: "17:06" },
  { name: "puurs-turnhout-2026-10-15-1706", from: "Puurs", to: "Turnhout", date: "2026-10-15", time: "17:06" },
];

const only = new Set(process.argv.slice(2));
const dir = new URL("../test/fixtures/irail/", import.meta.url);
await mkdir(dir, { recursive: true });
const manifest = new URL("requests.json", dir);
const requests: Record<string, string> = existsSync(manifest) ? JSON.parse(readFileSync(manifest, "utf8")) : {};

for (const q of queries.filter((q) => only.size === 0 || only.has(q.name))) {
  const url = connectionsUrl(q.from, q.to, brusselsToEpoch(q.date, q.time));
  if (/key|token|secret/i.test(url)) throw new Error(`refusing to record a credential-bearing URL: ${url}`);
  const res = await fetch(url, { headers: { "User-Agent": USER_AGENT, Accept: "application/json" } });
  if (!res.ok) throw new Error(`${q.name}: HTTP ${res.status}`);
  const body = await res.json();
  await writeFile(new URL(`${q.name}.json`, dir), `${JSON.stringify(body, null, 2)}\n`);
  requests[q.name] = url;
  console.log(`recorded ${q.name}`);
  await new Promise((r) => setTimeout(r, 400));
}

await writeFile(manifest, `${JSON.stringify(requests, null, 2)}\n`);
