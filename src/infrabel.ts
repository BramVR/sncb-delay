import { CliError } from "./errors.ts";
import { addMonths, brusselsToEpochSeconds } from "./time.ts";

export type EpochSeconds = number;

// One row where a train stopped. Pass-throughs are dropped at ingest, so a planned stop the train
// skipped is absent: "did not stop here".
export type StopRecord = {
  ptcar: number;
  plannedArr: EpochSeconds | null;
  plannedDep: EpochSeconds | null;
  actualArr: EpochSeconds | null;
  actualDep: EpochSeconds | null;
};

// operator: Infrabel's TRAIN_SERV ("SNCB/NMBS", "THI-FACT" for Eurostar, "EURSLEEPER").
export type TrainRun = { number: string; relation: string; operator: string; stops: StopRecord[] };

export type DayData = {
  date: string;
  dataset: string;
  url: string;
  license: "CC0 1.0";
  ingestedAt: string;
  trains: TrainRun[];
};

export type Point = {
  ptcar: number;
  nameNl: string;
  nameFr: string;
  commercialNl: string;
  commercialFr: string;
  classification: string;
};

export const LICENSE = "CC0 1.0";
export const MONTHLY_BASE = "https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory";
export const D1_DATASET = "ruwe-gegevens-van-stiptheid-d-1";
export const D1_URL = `https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/${D1_DATASET}/exports/csv?delimiter=%2C`;
export const POINTS_URL =
  "https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/operationele-punten-van-het-netwerk/exports/json?select=ptcarid,longnamedutch,longnamefrench,commerciallongnamedutch,commerciallongnamefrench,classification";
export const INFRABEL_ATTRIBUTION = {
  data: "Infrabel open data (https://opendata.infrabel.be): punctuality history and operational points",
  license: "CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data, attribution appreciated",
};

export const monthlyDataset = (month: string) => `Data_raw_punctuality_${month.replace("-", "")}.csv`;
export const monthlyUrl = (month: string) => `${MONTHLY_BASE}/${monthlyDataset(month)}`;
export const isMonthlyDataset = (dataset: string) => dataset.startsWith("Data_raw_punctuality_");

// Infrabel publishes a month around the 5th of the next month.
export function expectedPublication(month: string): string {
  return addMonths(`${month}-05`, 1);
}

// iRail labels trains "S32 2567"; Infrabel numbers them 2567 with RELATION "S32-2" or "IC 30".
export function trainNumber(label: string): string | null {
  return /(\d+)$/.exec(label.trim())?.[1] ?? null;
}

const product = (relation: string) => relation.trim().split(/[\s-]+/)[0] ?? "";

export function trainLabel(run: Pick<TrainRun, "number" | "relation">): string {
  const p = product(run.relation);
  return p ? `${p} ${run.number}` : run.number;
}

// Trains an ordinary SNCB/NMBS domestic ticket covers: operator SNCB/NMBS, minus the products below.
// ICE: NMBS's domestic ticket conditions
// (https://www.belgiantrain.be/nl/support/-/media/59904cd339bb41d38b499eaa57519623.ashx#page=1) and the
// Standard Ticket product sheet, whose Brussels-Liege ICE exception needs a supplement and another ticket
// (https://www.belgiantrain.be/-/media/files/pdf/productfiches/nl/standard-ticket-maroaa.ashx#page=3).
// INT (Benelux/EuroCity) stays in, unconfirmed; see README "Ticket validity".
// Operators and products seen in Infrabel data Sep-Nov 2026: SNCB/NMBS (IC, L, P, S*, EXTRA, INT,
// ICE, TGV, EURST, CHARTER), THI-FACT (EURST), EURSLEEPER (INT, L).
export const DOMESTIC_OPERATOR = "SNCB/NMBS";
export const EXCLUDED_PRODUCTS: Record<string, string> = {
  EURST: "Eurostar (ex-Thalys): own fares and reservation",
  TGV: "TGV: own fares and reservation",
  ICE: "ICE: Brussels-Liege only with a supplement and another ticket than an ordinary domestic one",
  CHARTER: "chartered train, not open to the public",
};

export function domesticTicketValid(run: Pick<TrainRun, "relation" | "operator">): boolean {
  return run.operator === DOMESTIC_OPERATOR && !(product(run.relation) in EXCLUDED_PRODUCTS);
}

// `unmapped`: a D-1 station name with no operational point; the row is skipped and reported.
export type Row = { date: string; number: string; relation: string; operator: string; stop: StopRecord | null; unmapped?: string };
export type RowParser = (fields: string[]) => Row;

const MONTHS: Record<string, string> = {
  JAN: "01", FEB: "02", MAR: "03", APR: "04", MAY: "05", JUN: "06",
  JUL: "07", AUG: "08", SEP: "09", OCT: "10", NOV: "11", DEC: "12",
};

// Monthly files write dates as 15OCT2026; D-1 uses ISO dates.
function isoDate(value: string): string {
  if (/^\d{4}-\d{2}-\d{2}$/.test(value)) return value;
  const m = /^(\d{2})([A-Z]{3})(\d{4})$/.exec(value);
  const month = m && MONTHS[m[2]!];
  if (!m || !month) throw new CliError("invalid_data", `unexpected Infrabel date ${JSON.stringify(value)}`);
  return `${m[3]}-${month}-${m[1]}`;
}

function epoch(date: string | undefined, time: string | undefined): EpochSeconds | null {
  if (!date || !time) return null;
  return brusselsToEpochSeconds(isoDate(date), time);
}

function columns<const N extends string>(header: string[], names: readonly N[]): Record<N, number> {
  const out = {} as Record<N, number>;
  for (const name of names) {
    const i = header.indexOf(name);
    if (i < 0) throw new CliError("invalid_data", `Infrabel CSV lacks column ${name}; header: ${header.join(",")}`);
    out[name] = i;
  }
  return out;
}

const MONTHLY_COLUMNS = [
  "DATDEP", "TRAIN_NO", "RELATION", "TRAIN_SERV", "OP1_COD", "THOP1_COD", "PTCAR_NO",
  "REAL_DATE_ARR", "REAL_TIME_ARR", "REAL_DATE_DEP", "REAL_TIME_DEP",
  "PLANNED_DATE_ARR", "PLANNED_TIME_ARR", "PLANNED_DATE_DEP", "PLANNED_TIME_DEP",
] as const;

// OP1_COD (real) / THOP1_COD (planned): P and D are pass-throughs; =, empty and the rare split/merge
// codes are stops. A planned stop the train skipped has real P and is dropped.
export function monthlyParser(header: string[]): RowParser {
  const c = columns(header, MONTHLY_COLUMNS);
  return (f) => {
    const row: Row = { date: isoDate(f[c.DATDEP]!), number: f[c.TRAIN_NO]!, relation: f[c.RELATION]!, operator: f[c.TRAIN_SERV]!, stop: null };
    const codes = [f[c.OP1_COD], f[c.THOP1_COD]];
    if (codes.includes("P") || codes.includes("D")) return row;
    row.stop = {
      ptcar: Number(f[c.PTCAR_NO]),
      plannedArr: epoch(f[c.PLANNED_DATE_ARR], f[c.PLANNED_TIME_ARR]),
      plannedDep: epoch(f[c.PLANNED_DATE_DEP], f[c.PLANNED_TIME_DEP]),
      actualArr: epoch(f[c.REAL_DATE_ARR], f[c.REAL_TIME_ARR]),
      actualDep: epoch(f[c.REAL_DATE_DEP], f[c.REAL_TIME_DEP]),
    };
    return row;
  };
}

const D1_COLUMNS = [
  "datdep", "train_no", "relation", "train_serv", "ptcar_lg_nm_nl",
  "real_date_arr", "real_time_arr", "real_date_dep", "real_time_dep",
  "planned_date_arr", "planned_time_arr", "planned_date_dep", "planned_time_dep",
] as const;

// D-1 has no stop codes. Heuristic: a middle row is a pass-through iff planned arrival equals planned
// departure and real arrival equals real departure. On September 2026 monthly data it agrees with the
// codes on 99.7% of rows (2807 stops look like pass-throughs, 651 pass-throughs look like stops, of 1.87M).
export function d1Parser(header: string[], ptcarByName: Map<string, number>): RowParser {
  const c = columns(header, D1_COLUMNS);
  return (f) => {
    const row: Row = { date: f[c.datdep]!, number: f[c.train_no]!, relation: f[c.relation]!, operator: f[c.train_serv]!, stop: null };
    const plannedArr = epoch(f[c.planned_date_arr], f[c.planned_time_arr]);
    const plannedDep = epoch(f[c.planned_date_dep], f[c.planned_time_dep]);
    const actualArr = epoch(f[c.real_date_arr], f[c.real_time_arr]);
    const actualDep = epoch(f[c.real_date_dep], f[c.real_time_dep]);
    const middle = (plannedArr !== null || actualArr !== null) && (plannedDep !== null || actualDep !== null);
    if (middle && plannedArr === plannedDep && actualArr === actualDep) return row;
    const name = f[c.ptcar_lg_nm_nl]!;
    const ptcar = ptcarByName.get(name.toUpperCase());
    if (ptcar === undefined) return { ...row, unmapped: name };
    row.stop = { ptcar, plannedArr, plannedDep, actualArr, actualDep };
    return row;
  };
}

// Infrabel CSVs carry no quoted fields today; handle quotes anyway rather than misread a row.
export function splitCsv(line: string): string[] {
  if (!line.includes('"')) return line.split(",");
  const out: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quoted) {
      if (c === '"' && line[i + 1] === '"') (field += '"'), i++;
      else if (c === '"') quoted = false;
      else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ",") out.push(field), (field = "");
    else field += c;
  }
  out.push(field);
  return out;
}

export async function* lines(stream: ReadableStream<Uint8Array>): AsyncGenerator<string> {
  const decoder = new TextDecoder();
  let rest = "";
  for await (const chunk of stream) {
    const parts = (rest + decoder.decode(chunk, { stream: true })).split("\n");
    rest = parts.pop()!;
    for (const part of parts) yield part.endsWith("\r") ? part.slice(0, -1) : part;
  }
  rest += decoder.decode();
  if (rest) yield rest;
}

// --- operational points -------------------------------------------------------------------

export function parsePoints(body: unknown): Point[] {
  if (!Array.isArray(body)) throw new CliError("invalid_data", "Infrabel operational points: expected a JSON array");
  return body.map((r: any): Point => {
    const ptcar = Number(r?.ptcarid);
    if (!Number.isInteger(ptcar) || typeof r.longnamedutch !== "string") {
      throw new CliError("invalid_data", `Infrabel operational points: unexpected record ${JSON.stringify(r).slice(0, 200)}`);
    }
    const str = (v: unknown) => (typeof v === "string" ? v : "");
    return {
      ptcar,
      nameNl: r.longnamedutch,
      nameFr: str(r.longnamefrench),
      commercialNl: str(r.commerciallongnamedutch) || r.longnamedutch,
      commercialFr: str(r.commerciallongnamefrench),
      classification: str(r.classification),
    };
  });
}

const PASSENGER = new Set(["Station", "Stopplaats"]);
const names = (p: Point) => [p.nameNl, p.nameFr, p.commercialNl, p.commercialFr];

export type Stations = {
  byPtcar: Map<number, Point>;
  ptcarByLongName: Map<string, number>;
  // Exact case-insensitive match on the four name fields, passenger stations first; never a substring match.
  find(name: string): Point | { candidates: Point[] };
  resolve(name: string, flag: string): Point;
};

export function stations(points: Point[]): Stations {
  const byName = new Map<string, Point[]>();
  for (const p of points) {
    for (const n of new Set(names(p).filter(Boolean).map((n) => n.toLowerCase()))) byName.set(n, [...(byName.get(n) ?? []), p]);
  }
  const find = (name: string): Point | { candidates: Point[] } => {
    const all = byName.get(name.trim().toLowerCase()) ?? [];
    const passenger = all.filter((p) => PASSENGER.has(p.classification));
    const pool = passenger.length ? passenger : all;
    return pool.length === 1 ? pool[0]! : { candidates: pool };
  };
  return {
    byPtcar: new Map(points.map((p) => [p.ptcar, p])),
    ptcarByLongName: new Map(points.map((p) => [p.nameNl.toUpperCase(), p.ptcar])),
    find,
    resolve(name, flag) {
      const hit = find(name);
      if ("ptcar" in hit) return hit;
      const q = name.trim().toLowerCase();
      const candidates = hit.candidates.length
        ? hit.candidates
        : points.filter((p) => PASSENGER.has(p.classification) && names(p).some((n) => n.toLowerCase().includes(q))).slice(0, 10);
      const list = candidates.map((p) => ({ ptcar: p.ptcar, name: p.commercialNl, classification: p.classification }));
      if (hit.candidates.length) {
        throw new CliError("ambiguous_station", `${flag}: ${JSON.stringify(name)} matches several Infrabel points`, 1, { candidates: list });
      }
      throw new CliError("unknown_station", `${flag}: no Infrabel station named exactly ${JSON.stringify(name)}`, 1, { candidates: list });
    },
  };
}
