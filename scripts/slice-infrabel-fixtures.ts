// Cuts small offline test fixtures from real Infrabel files (never fetched by tests).
// Usage: node scripts/slice-infrabel-fixtures.ts MONTHLY_DIR POINTS_JSON D1_CSV
//   MONTHLY_DIR holds Data_raw_punctuality_YYYYMM.csv; POINTS_JSON and D1_CSV are raw downloads of
//   POINTS_URL and D1_URL from src/infrabel.ts.
import { createReadStream, readFileSync } from "node:fs";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { createInterface } from "node:readline";

const [monthlyDir, pointsPath, d1Path] = process.argv.slice(2);
if (!monthlyDir || !pointsPath || !d1Path) throw new Error("usage: node scripts/slice-infrabel-fixtures.ts MONTHLY_DIR POINTS_JSON D1_CSV");

// Puurs, Antwerpen-Berchem, Lier, Turnhout: keep every train that stops at two of them in the evening.
const KEY = new Set(["977", "139", "732", "1161"]);
const DATES: Record<string, string[]> = { "202609": ["15SEP2026"], "202610": ["05OCT2026", "06OCT2026", "07OCT2026", "10OCT2026", "15OCT2026"] };
const FROM_H = 17;
const TO_H = 20;
// Lookalikes the station resolver must not confuse with the stations above.
const LOOKALIKES = [1085, 733, 243, 1302, 2279];
const D1_TRAINS = new Set(["4238", "2567", "13861"]);
// Trains the tests name, kept whole on every fixture date even when they skip key stations.
const ALWAYS = new Set(["2567", "2568", "4238", "4239", "2867", "3416"]);
// Single real cases, kept whole: date -> trains. 2026-09-16: Veurne -> Antwerpen-Berchem 13:01 (IC 3035
// leaves Veurne 5 s early; the reroute changes at Antwerpen-Zuid onto S32 2364). 2026-09-09: IC 2810
// and IC 2309 both leave Gent-Sint-Pieters in the 11:41 minute (11:41:00, 11:41:24). 2026-10-25: S1 1974
// runs through the hour repeated by the autumn clock change. 2026-09-04: L 4881 (Antoing 09:33 -> Blaton
// 09:46) left Antoing at 11:17; L 4882 behind it reached Blaton at 10:46:14.
const CASES: Record<string, string[]> = { "16SEP2026": ["3035", "2364"], "09SEP2026": ["2810", "2309"], "25OCT2026": ["1974"], "04SEP2026": ["4881", "4882"] };

const out = new URL("../test/fixtures/infrabel/", import.meta.url);
await mkdir(out, { recursive: true });
const ptcars = new Set<number>(LOOKALIKES);

for (const [month, dates] of Object.entries(DATES)) {
  const rows = new Map<string, string[]>();
  const cases: string[] = [];
  const keyStops = new Map<string, Set<string>>();
  let header = "";
  for await (const line of createInterface({ input: createReadStream(join(monthlyDir, `Data_raw_punctuality_${month}.csv`)) })) {
    if (!header) {
      header = line;
      continue;
    }
    const f = line.split(",");
    const train = `${f[0]},${f[2]}`;
    if (CASES[f[0]!]?.includes(f[2]!)) cases.push(line);
    if (!dates.includes(f[0]!)) continue;
    rows.set(train, [...(rows.get(train) ?? []), line]);
    const time = f[16] || f[15] || "";
    const hour = Number(time.split(":")[0]);
    const stop = f[5] !== "P" && f[5] !== "D" && f[6] !== "P" && f[6] !== "D";
    if (stop && KEY.has(f[7]!) && hour >= FROM_H && hour < TO_H) keyStops.set(train, (keyStops.get(train) ?? new Set()).add(f[7]!));
  }
  const kept = [...rows].filter(([train]) => (keyStops.get(train)?.size ?? 0) >= 2 || ALWAYS.has(train.split(",")[1]!));
  const lines = [...kept.flatMap(([, l]) => l), ...cases];
  for (const l of lines) ptcars.add(Number(l.split(",")[7]));
  await writeFile(new URL(`monthly-${month}.csv`, out), `${[header, ...lines].join("\n")}\n`);
  console.log(`monthly-${month}.csv: ${kept.length} trains, ${cases.length} case rows`);
}

const d1 = readFileSync(d1Path, "utf8").split("\n");
const d1Rows = d1.slice(1).filter((l) => D1_TRAINS.has(l.split(",")[1]!));
await writeFile(new URL("d1.csv", out), `${[d1[0], ...d1Rows].join("\n")}\n`);
console.log(`d1.csv: ${d1Rows.length} rows`);

const points = JSON.parse(readFileSync(pointsPath, "utf8")) as { ptcarid: string; longnamedutch: string }[];
const names = new Set(d1Rows.map((l) => l.split(",")[12]));
const slice = points.filter((p) => ptcars.has(Number(p.ptcarid)) || names.has(p.longnamedutch));
await writeFile(new URL("points.json", out), `${JSON.stringify(slice)}\n`);
console.log(`points.json: ${slice.length} points`);
