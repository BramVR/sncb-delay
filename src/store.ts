import { randomBytes } from "node:crypto";
import { mkdir, readFile, rename, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { CliError } from "./errors.ts";
import { type DayData, isMonthlyDataset, LICENSE, type Point, type StopRecord, type TrainRun } from "./infrabel.ts";
import { repeatedHour } from "./time.ts";

// day@2 added each train's operator (TRAIN_SERV); day@1 files cannot tell a Eurostar from an IC.
const DAY_SCHEMA = "sncb-delay/day@2";
const POINTS_SCHEMA = "sncb-delay/points@1";

export function defaultStoreDir(env: Record<string, string | undefined>, platform: string, home: string): string {
  if (env.SNCB_DELAY_STORE) return env.SNCB_DELAY_STORE;
  if (platform === "darwin") return join(home, "Library", "Application Support", "sncb-delay");
  if (platform === "win32") return join(env.LOCALAPPDATA || join(home, "AppData", "Local"), "sncb-delay");
  return join(env.XDG_DATA_HOME || join(home, ".local", "share"), "sncb-delay");
}

// Temp file + rename: a crash never leaves a half-written file, and a rerun converges.
async function writeAtomic(path: string, data: Uint8Array | string): Promise<void> {
  const tmp = `${path}.${process.pid}.${randomBytes(4).toString("hex")}.tmp`;
  try {
    await writeFile(tmp, data);
    await rename(tmp, path);
  } catch (err) {
    await rm(tmp, { force: true });
    throw new CliError("store_error", `cannot write ${path}: ${(err as Error).message}`);
  }
}

async function readOptional(path: string): Promise<Buffer | null> {
  try {
    return await readFile(path);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw new CliError("store_error", `cannot read ${path}: ${(err as Error).message}`);
  }
}

const dayPath = (dir: string, date: string) => join(dir, "days", `${date}.json.gz`);

// On disk a stop is [ptcar, plannedArr, plannedDep, actualArr, actualDep] and a train [number, relation, operator, stops].
type StopTuple = [number, number | null, number | null, number | null, number | null];
type TrainTuple = [string, string, string, StopTuple[]];

export async function writeDay(dir: string, day: DayData): Promise<void> {
  await mkdir(join(dir, "days"), { recursive: true });
  const trains: TrainTuple[] = day.trains.map((t) => [
    t.number,
    t.relation,
    t.operator,
    t.stops.map((s): StopTuple => [s.ptcar, s.plannedArr, s.plannedDep, s.actualArr, s.actualDep]),
  ]);
  const doc = {
    schema: DAY_SCHEMA,
    date: day.date,
    dataset: day.dataset,
    url: day.url,
    license: day.license,
    ingestedAt: day.ingestedAt,
    trainFields: ["number", "relation", "operator", "stops"],
    stopFields: ["ptcar", "plannedArr", "plannedDep", "actualArr", "actualDep"],
    trains,
  };
  await writeAtomic(dayPath(dir, day.date), gzipSync(JSON.stringify(doc)));
}

const isTime = (v: unknown) => v === null || Number.isInteger(v);
const isStopTuple = (s: any): s is StopTuple => Array.isArray(s) && s.length === 5 && Number.isInteger(s[0]) && s.slice(1).every(isTime);
const isTrainTuple = (t: any): t is TrainTuple =>
  Array.isArray(t) && typeof t[0] === "string" && typeof t[1] === "string" && typeof t[2] === "string" && Array.isArray(t[3]) && t[3].every(isStopTuple);

// An actual time in the hour repeated by the autumn change (either instance) cannot be placed: route
// order and Infrabel's DELAY columns disagree on 2026-10-25 (S1 1974: order says 67:26 late at
// Antwerpen-Centraal, DELAY_ARR 7:26), and either reading turns into a claim. Read as missing, which
// the search never uses and check reports, so a store ingested before this rule reads the same.
const placeable = (t: number | null) => (t !== null && (repeatedHour(t) || repeatedHour(t - 3600)) ? null : t);

type Decoded = { day: DayData } | { problem: string; dataset: string | null };

function decode(gz: Buffer, date: string): Decoded {
  let doc: any;
  try {
    doc = JSON.parse(gunzipSync(gz).toString("utf8"));
  } catch (err) {
    return { problem: `is unreadable (${(err as Error).message})`, dataset: null };
  }
  const dataset = typeof doc?.dataset === "string" ? doc.dataset : null;
  if (typeof doc?.schema === "string" && doc.schema !== DAY_SCHEMA && doc.schema.startsWith("sncb-delay/day@")) {
    return { problem: `was written by an older sncb-delay (${doc.schema}, need ${DAY_SCHEMA})`, dataset };
  }
  const valid =
    doc?.schema === DAY_SCHEMA &&
    doc.date === date &&
    typeof doc.dataset === "string" &&
    typeof doc.url === "string" &&
    typeof doc.ingestedAt === "string" &&
    Array.isArray(doc.trains) &&
    doc.trains.every(isTrainTuple);
  if (!valid) return { problem: `is not a valid ${DAY_SCHEMA} file`, dataset };
  const trains = (doc.trains as TrainTuple[]).map(
    ([number, relation, operator, stops]): TrainRun => ({
      number,
      relation,
      operator,
      stops: stops.map(([ptcar, plannedArr, plannedDep, actualArr, actualDep]): StopRecord => ({
        ptcar,
        plannedArr,
        plannedDep,
        actualArr: placeable(actualArr),
        actualDep: placeable(actualDep),
      })),
    }),
  );
  return { day: { date, dataset: doc.dataset, url: doc.url, license: LICENSE, ingestedAt: doc.ingestedAt, trains } };
}

export async function readDay(dir: string, date: string): Promise<DayData | null> {
  const path = dayPath(dir, date);
  const gz = await readOptional(path);
  if (!gz) return null;
  const decoded = decode(gz, date);
  if ("day" in decoded) return decoded.day;
  // Any ingest replaces such a file (see storedDataset); D-1 only holds yesterday.
  const month = `rerun \`sncb-delay ingest --month ${date.slice(0, 7)}\``;
  const rerun = decoded.dataset !== null && isMonthlyDataset(decoded.dataset) ? month : `${month} once Infrabel publishes it, or \`sncb-delay ingest --yesterday\` if ${date} is yesterday`;
  throw new CliError("store_error", `${path} ${decoded.problem}; ${rerun}`);
}

// The dataset of a usable stored day, or null. An unreadable or older-format file holds no usable
// data, monthly or not, so any ingest may replace it.
export async function storedDataset(dir: string, date: string): Promise<string | null> {
  const gz = await readOptional(dayPath(dir, date));
  if (!gz) return null;
  const decoded = decode(gz, date);
  return "day" in decoded ? decoded.day.dataset : null;
}

const pointsPath = (dir: string) => join(dir, "points.json");

export async function writePoints(dir: string, points: Point[], meta: { url: string; fetchedAt: string }): Promise<void> {
  await mkdir(dir, { recursive: true });
  await writeAtomic(pointsPath(dir), `${JSON.stringify({ schema: POINTS_SCHEMA, ...meta, license: LICENSE, points }, null, 1)}\n`);
}

export async function readPoints(dir: string): Promise<Point[] | null> {
  const text = await readOptional(pointsPath(dir));
  if (!text) return null;
  let doc: any;
  try {
    doc = JSON.parse(text.toString("utf8"));
  } catch {
    doc = null;
  }
  if (doc?.schema !== POINTS_SCHEMA || !Array.isArray(doc.points)) {
    throw new CliError("store_error", `${pointsPath(dir)} is not valid; rerun ingest with --refresh-points`);
  }
  return doc.points as Point[];
}
