import { constants, createReadStream } from "node:fs";
import { access, stat } from "node:fs/promises";
import { Readable } from "node:stream";
import { CliError } from "./errors.ts";
import {
  D1_DATASET,
  D1_URL,
  type DayData,
  expectedPublication,
  INFRABEL_ATTRIBUTION,
  isMonthlyDataset,
  LICENSE,
  d1Parser,
  lines,
  monthlyParser,
  monthlyDataset,
  monthlyUrl,
  type Point,
  POINTS_URL,
  parsePoints,
  splitCsv,
  stations,
  type TrainRun,
} from "./infrabel.ts";
import { type FetchLike, USER_AGENT } from "./irail.ts";
import { readDay, readPoints, storedDataset, writeDay, writePoints } from "./store.ts";
import { addDays, localDate, repeatedHour } from "./time.ts";

export type IngestDeps = { fetch: FetchLike; now: () => number };
export type IngestSource = { kind: "month"; month: string; file?: string } | { kind: "yesterday"; file?: string };

type DaySummary = { date: string; trains: number; stops: number; written: boolean; skipped?: string };

const headers = { "User-Agent": USER_AGENT };

export async function ensurePoints(dir: string, deps: IngestDeps, refresh: boolean): Promise<{ points: Point[]; fetched: boolean }> {
  const stored = refresh ? null : await readPoints(dir);
  if (stored) return { points: stored, fetched: false };
  let res: Awaited<ReturnType<FetchLike>>;
  let text: string;
  try {
    res = await deps.fetch(POINTS_URL, { headers: { ...headers, Accept: "application/json" } });
    text = await res.text();
  } catch (err) {
    throw new CliError("download_error", `Infrabel operational points request failed: ${(err as Error).message}`, 1, { url: POINTS_URL });
  }
  if (res.status !== 200) throw new CliError("download_error", `Infrabel operational points: HTTP ${res.status}`, 1, { url: POINTS_URL });
  let body: unknown;
  try {
    body = JSON.parse(text);
  } catch {
    throw new CliError("download_error", "Infrabel operational points: response is not JSON", 1, { url: POINTS_URL });
  }
  const points = parsePoints(body);
  await writePoints(dir, points, { url: POINTS_URL, fetchedAt: new Date(deps.now()).toISOString() });
  return { points, fetched: true };
}

async function open(source: IngestSource, url: string, deps: IngestDeps): Promise<ReadableStream<Uint8Array>> {
  if (source.file) {
    try {
      await access(source.file, constants.R_OK);
    } catch (err) {
      throw new CliError("input_error", `--file: cannot read ${source.file} (${(err as Error).message})`);
    }
    // A directory passes the access check and only fails mid-stream (EISDIR), outside any handler.
    if (!(await stat(source.file)).isFile()) throw new CliError("input_error", `--file: ${source.file} is not a file`);
    return Readable.toWeb(createReadStream(source.file)) as ReadableStream<Uint8Array>;
  }
  let res: Awaited<ReturnType<FetchLike>>;
  try {
    res = await deps.fetch(url, { headers: { ...headers, Accept: "text/csv" } });
  } catch (err) {
    throw new CliError("download_error", `download failed: ${(err as Error).message}`, 1, { url });
  }
  if (res.status === 404 && source.kind === "month") {
    const expected = expectedPublication(source.month);
    throw new CliError("not_published", `Infrabel has not published ${source.month} yet; expected around ${expected}`, 1, {
      url,
      expectedPublication: expected,
      nextSteps: [
        `Rerun \`sncb-delay ingest --month ${source.month}\` on or after ${expected}.`,
        "For yesterday's trains, run `sncb-delay ingest --yesterday` (daily, Infrabel D-1 data).",
      ],
    });
  }
  if (res.status !== 200 || !res.body) throw new CliError("download_error", `download failed: HTTP ${res.status}`, 1, { url });
  return res.body;
}

const stopTime = (s: TrainRun["stops"][number]) => s.plannedArr ?? s.plannedDep ?? s.actualArr ?? s.actualDep ?? 0;

// Autumn change: 02:00-02:59 happens twice and parses to the first instance. A run's planned times,
// in route order, never go back: move a suffix of its repeated-hour times to the second instance,
// choosing among the orders that never go back the one with the shortest span, ties to the first
// hour.
function resolveRepeatedHour(times: (number | null)[]): (number | null)[] {
  const ambiguous = times.flatMap((t, i) => (t !== null && repeatedHour(t) ? [i] : []));
  if (ambiguous.length === 0) return times;
  let best: { span: number; times: (number | null)[] } | null = null;
  for (let k = ambiguous.length; k >= 0; k--) {
    const later = new Set(ambiguous.slice(k));
    const shifted = times.map((t, i) => (t !== null && later.has(i) ? t + 3600 : t));
    const known = shifted.filter((t): t is number => t !== null);
    if (known.some((t, i) => i > 0 && t < known[i - 1]!)) continue;
    const span = known.at(-1)! - known[0]!;
    if (!best || span < best.span) best = { span, times: shifted };
  }
  return best?.times ?? times;
}

// An actual time in the repeated hour cannot be placed: route order and Infrabel's DELAY columns
// disagree on 2026-10-25 (S1 1974: order says 67:26 late at Antwerpen-Centraal, DELAY_ARR 7:26), and
// either reading turns into a claim. Stored as missing, which the search never uses and check reports.
const placeable = (t: number | null) => (t !== null && repeatedHour(t) ? null : t);

function resolveRun(stops: TrainRun["stops"]): TrainRun["stops"] {
  const planned = resolveRepeatedHour(stops.flatMap((s) => [s.plannedArr, s.plannedDep]));
  const at = (i: number) => planned[i] ?? null;
  return stops.map((s, i) => ({ ...s, plannedArr: at(2 * i), plannedDep: at(2 * i + 1), actualArr: placeable(s.actualArr), actualDep: placeable(s.actualDep) }));
}

// Same input, same file: trains by number, stops in time order (stable for equal times).
function normalize(trains: Iterable<TrainRun>): TrainRun[] {
  return [...trains]
    .filter((t) => t.stops.length > 0)
    .map((t) => ({ ...t, stops: resolveRun(t.stops).sort((a, b) => stopTime(a) - stopTime(b)) }))
    .sort((a, b) => a.number.localeCompare(b.number, "en", { numeric: true }));
}

function merge(into: Map<string, TrainRun>, trains: TrainRun[]): void {
  for (const t of trains) {
    const known = into.get(t.number);
    if (known) known.stops.push(...t.stops);
    else into.set(t.number, { ...t, stops: [...t.stops] });
  }
}

export async function ingest(source: IngestSource, dir: string, deps: IngestDeps, refreshPoints: boolean) {
  const dataset = source.kind === "month" ? monthlyDataset(source.month) : D1_DATASET;
  const url = source.kind === "month" ? monthlyUrl(source.month) : D1_URL;
  const { points, fetched } = await ensurePoints(dir, deps, refreshPoints);
  const input = lines(await open(source, url, deps));
  const ingestedAt = new Date(deps.now()).toISOString();

  const first = await input.next();
  const header = first.done ? [] : splitCsv(first.value.replace(/^﻿/, ""));
  const parse = source.kind === "month" ? monthlyParser(header) : d1Parser(header, stations(points).ptcarByLongName);

  const days: DaySummary[] = [];
  const written = new Set<string>();
  const unmapped = new Set<string>();
  let date: string | null = null;
  let buffer = new Map<string, TrainRun>();

  // Bounded memory: one service date at a time. A date that comes back after its flush is merged
  // with what was already written, never overwritten.
  async function flush(): Promise<void> {
    if (date === null) return;
    const trains = new Map<string, TrainRun>();
    if (written.has(date)) merge(trains, (await readDay(dir, date))!.trains);
    merge(trains, [...buffer.values()]);
    const list = normalize(trains.values());
    const summary: DaySummary = { date, trains: list.length, stops: list.reduce((n, t) => n + t.stops.length, 0), written: false };
    const stored = source.kind === "yesterday" && !written.has(date) ? await storedDataset(dir, date) : null;
    if (stored !== null && isMonthlyDataset(stored)) {
      summary.skipped = `monthly data (${stored}) already stored; D-1 never overwrites it`;
    } else {
      const day: DayData = { date, dataset, url, license: LICENSE, ingestedAt, trains: list };
      await writeDay(dir, day);
      written.add(date);
      summary.written = true;
    }
    const i = days.findIndex((d) => d.date === summary.date);
    if (i >= 0) days[i] = summary;
    else days.push(summary);
    buffer = new Map();
  }

  for await (const line of input) {
    if (line === "") continue;
    const row = parse(splitCsv(line));
    if (row.unmapped !== undefined) {
      unmapped.add(row.unmapped);
      continue;
    }
    if (source.kind === "month" && !row.date.startsWith(source.month)) {
      throw new CliError("invalid_data", `row dated ${row.date} is outside --month ${source.month}; is --file the right month?`);
    }
    if (row.date !== date) {
      await flush();
      date = row.date;
    }
    let train = buffer.get(row.number);
    if (!train) buffer.set(row.number, (train = { number: row.number, relation: row.relation, operator: row.operator, stops: [] }));
    if (row.stop) train.stops.push(row.stop);
  }
  await flush();
  if (days.length === 0) throw new CliError("invalid_data", `${source.file ?? url}: no Infrabel rows found`);

  const notes: string[] = [];
  if (source.kind === "yesterday") {
    const yesterday = addDays(localDate(deps.now()), -1);
    if (!days.some((d) => d.date === yesterday)) notes.push(`The D-1 dataset did not contain ${yesterday}; it held ${days.map((d) => d.date).join(", ")}.`);
    notes.push("D-1 data has no stop codes: stops are inferred (a middle row whose arrival equals its departure is a pass-through, ~99.7% agreement with the codes). The monthly file replaces it once published.");
  }
  if (unmapped.size) notes.push(`Skipped rows at stations missing from the operational points: ${[...unmapped].sort().join(", ")}. Try --refresh-points.`);

  return {
    schema: "sncb-delay/ingest@1",
    dataset,
    url,
    ...(source.file ? { file: source.file } : {}),
    store: dir,
    points: { count: points.length, fetched },
    days: days.sort((a, b) => a.date.localeCompare(b.date)),
    attribution: INFRABEL_ATTRIBUTION,
    notes,
  };
}
