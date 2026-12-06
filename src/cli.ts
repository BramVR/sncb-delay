import { readFile } from "node:fs/promises";
import { type ParseArgsOptionsConfig, parseArgs } from "node:util";
import {
  type ActualsSource,
  type ActualsStatus,
  applyActuals,
  mergeFlags,
  parseActualsFile,
  unmatchedTrains,
} from "./actuals.ts";
import { CliError } from "./errors.ts";
import { evaluate, type Journey, type Leg } from "./evaluate.ts";
import { type Connections, createIrailClient, type FetchLike } from "./irail.ts";
import { COMPENSATION_URL_NL, compensation, DELAY_CERTIFICATE_URL, TICKET_TYPES, type TicketType } from "./rules.ts";
import { addDays, brusselsToEpoch, fromIso, isCalendarDate, localTime, toIso } from "./time.ts";

export type Deps = {
  fetch: FetchLike;
  readInput: (pathOrDash: string) => Promise<string>;
  minIntervalMs?: number;
  now?: () => number;
};

export type Result = { code: number; output: unknown };

export const ATTRIBUTION = {
  data: "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
  license: "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)",
};

const SUBMIT = "manual: log in to My NMBS and paste these values";
const DATE = /^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/;
const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/;

const USAGE = `sncb-delay: check SNCB/NMBS train delays and prepare compensation claims (JSON output)

Usage:
  sncb-delay check --date YYYY-MM-DD --from STATION --to STATION --dep HH:MM
                   [--ticket ${TICKET_TYPES.join("|")}] [--price EUR]
                   [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                   [--min-transfer MIN] [--offline]
  sncb-delay claim [--check FILE|-] [--format json|text] [--force]
`;

function parse<const T extends ParseArgsOptionsConfig>(args: string[], options: T) {
  try {
    return parseArgs({ args, options, strict: true, allowPositionals: false }).values;
  } catch (err) {
    throw new CliError("usage", `${(err as Error).message}; run sncb-delay --help`);
  }
}

function required(value: string | undefined, flag: string, pattern?: RegExp): string {
  if (value === undefined || value.trim() === "") throw new CliError("usage", `missing ${flag}`);
  if (pattern && !pattern.test(value)) throw new CliError("usage", `${flag}: invalid value ${JSON.stringify(value)}`);
  return value;
}

function number(value: string | undefined, flag: string, isValid: (n: number) => boolean): number | undefined {
  if (value === undefined) return undefined;
  const n = Number(value);
  if (value.trim() === "" || !isValid(n)) throw new CliError("usage", `${flag}: invalid value ${JSON.stringify(value)}`);
  return n;
}

function trains(legs: Leg[]): string[] {
  return legs.map((leg) => leg.train);
}

function irailResult(c: Connections, offline: boolean): string {
  if (offline) return "skipped realtime (--offline); timetable only";
  return c.realtime
    ? "realtime present"
    : "no realtime: every delay is 0 and nothing is canceled (iRail reports 0 for missing data)";
}

export async function runCheck(args: string[], deps: Deps): Promise<Result> {
  const v = parse(args, {
    date: { type: "string" },
    from: { type: "string" },
    to: { type: "string" },
    dep: { type: "string" },
    ticket: { type: "string", default: "single" },
    price: { type: "string" },
    actuals: { type: "string" },
    delay: { type: "string", multiple: true, default: [] },
    "observed-arrival": { type: "string" },
    "min-transfer": { type: "string", default: "2" },
    offline: { type: "boolean", default: false },
  });
  const date = required(v.date, "--date", DATE);
  if (!isCalendarDate(date)) throw new CliError("usage", `--date: no such calendar date ${JSON.stringify(date)}`);
  const from = required(v.from, "--from");
  const to = required(v.to, "--to");
  const dep = required(v.dep, "--dep", HHMM);
  const ticket = v.ticket as TicketType;
  if (!TICKET_TYPES.includes(ticket)) throw new CliError("usage", `--ticket: expected one of ${TICKET_TYPES.join(", ")}`);
  const price = number(v.price, "--price", (n) => Number.isFinite(n) && n >= 0);
  const minTransfer = number(v["min-transfer"], "--min-transfer", (n) => Number.isInteger(n) && n >= 0) ?? 2;
  const offline = v.offline;

  const fromFile = v.actuals === undefined ? null : parseActualsFile(await readOrFail(deps, v.actuals, "--actuals"));
  const manual = mergeFlags(fromFile, v.delay, v["observed-arrival"]);

  const client = createIrailClient({ fetch: deps.fetch, useRealtime: !offline, minIntervalMs: deps.minIntervalMs, now: deps.now });
  const depMs = brusselsToEpoch(date, dep);
  if (localTime(depMs) !== dep) throw new CliError("usage", `--dep: ${dep} does not exist on ${date} in Belgium (DST change)`);
  let observedArrival: string | null = null;
  if (manual?.observedArrival) {
    let ms = brusselsToEpoch(date, manual.observedArrival);
    if (ms < depMs) ms = brusselsToEpoch(addDays(date, 1), manual.observedArrival);
    if (localTime(ms) !== manual.observedArrival) {
      throw new CliError("invalid_actuals", `observed arrival ${manual.observedArrival} does not exist in Belgium on that date (DST change)`);
    }
    observedArrival = toIso(ms);
  }
  const found = await client.connections(from, to, depMs);
  const journey = found.journeys.find((j) => fromIso(j.legs[0]!.from.planned) === depMs);
  if (!journey) {
    throw new CliError("no_matching_departure", `no connection from ${from} to ${to} departs at ${dep} on ${date}`, 2, {
      nearest: found.journeys.map((j) => ({ departure: localTime(fromIso(j.legs[0]!.from.planned)), trains: trains(j.legs) })),
    });
  }

  const matched = new Map<string, string>();
  const planned = applyActuals(journey, manual, matched);
  const first = planned.legs[0]!;
  const last = planned.legs.at(-1)!;
  const responses: { label: string; connections: Connections }[] = [{ label: "irail", connections: found }];

  async function findAlternatives(stationId: string, readyAt: number): Promise<Journey[]> {
    const alt = await client.connections(stationId, last.to.station.id, readyAt);
    responses.push({ label: `irail alternatives from ${stationId} at ${localTime(readyAt)}`, connections: alt });
    return alt.journeys.map((j) => applyActuals(j, manual, matched));
  }


  const ev = await evaluate(planned, { minTransfer, observedArrival }, findAlternatives);

  const sources: ActualsSource[] = responses
    .filter((r) => r.connections.realtime)
    .map((r) => ({ kind: "irail", url: r.connections.url }));
  if (manual) sources.push({ kind: "manual", label: manual.label });
  const tried = responses.map((r) => ({ source: r.label, result: irailResult(r.connections, offline) }));
  if (manual) tried.push({ source: "manual", result: matched.size ? `applied to ${[...matched.values()].join(", ")}` : "matched no train" });
  // A computed arrival still in the future rests on forecasts or timetable times, not actuals.
  const finished = ev.actualArrival !== null && fromIso(ev.actualArrival) <= (deps.now ?? Date.now)();
  const actuals: ActualsStatus = {
    available: finished,
    sources,
    tried,
  };

  const notes: string[] = [];
  if (ev.actualArrival !== null && !finished) {
    notes.push(`The journey has not finished yet (forecast arrival ${localTime(fromIso(ev.actualArrival))}); rerun after arrival.`);
  }
  if (ev.unknownActuals.length) notes.push(`Actual arrival delay unknown for: ${ev.unknownActuals.join(", ")}.`);
  if (!actuals.available) {
    notes.push(
      `Next steps: get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and rerun with --actuals FILE, --delay "TRAIN=MIN" or --observed-arrival HH:MM. Actuals are never guessed.`,
    );
  }
  if (ev.fasterIfOnTime) {
    notes.push(
      `If ${ev.fasterIfOnTime.assumedOnTime.join(", ")} ran on time, ${trains(ev.fasterIfOnTime.legs).join(" + ")} would have arrived at ${localTime(fromIso(ev.fasterIfOnTime.arrival))}; their actuals are unknown, so the delay above does not assume it. Compensation does not apply if that train was catchable and under 60 minutes late.`,
    );
  }
  if (ev.noAlternativeFrom) notes.push(`No catchable alternative found from ${ev.noAlternativeFrom.name}.`);
  const unmatched = unmatchedTrains(manual, matched);
  if (unmatched.length) notes.push(`Manual actuals matched no train on this journey or its alternatives: ${unmatched.join(", ")}.`);

  return {
    code: 0,
    output: {
      schema: "sncb-delay/check@1",
      query: { date, from, to, dep, ticket, ...(price === undefined ? {} : { priceEur: price }), minTransfer, offline },
      planned: { departure: first.from.planned, arrival: last.to.planned, legs: planned.legs },
      actuals,
      actualArrival: finished ? ev.actualArrival : null,
      arrivalBasis: finished ? ev.arrivalBasis : null,
      delayMinutes: finished ? ev.delayMinutes : null,
      missedConnections: ev.missedConnections,
      fastestAlternative: ev.fastestAlternative,
      fasterIfOnTime: ev.fasterIfOnTime,
      trainsTaken: ev.trainsTaken,
      compensation: compensation(ticket, finished ? ev.delayMinutes : null, date, price),
      attribution: ATTRIBUTION,
      notes,
    },
  };
}

type CheckOutput = {
  schema: "sncb-delay/check@1";
  query: { date: string; ticket: string };
  planned: { departure: string; arrival: string; legs: Leg[] };
  actualArrival: string | null;
  delayMinutes: number | null;
  trainsTaken: string[];
  compensation: { ticket: string; tracks: { track: string; reached: boolean | null; claimDeadline?: string }[] };
};

function parseCheck(text: string): CheckOutput {
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    throw new CliError("invalid_check", "check input is not JSON; pipe the output of `sncb-delay check`");
  }
  const check = raw as any;
  if (check?.error) throw new CliError("invalid_check", "check input is an error result, not a check");
  if (check?.schema !== "sncb-delay/check@1" || !isCheck(check)) {
    throw new CliError("invalid_check", 'check input is not a valid "sncb-delay/check@1" document');
  }
  return check;
}

const isString = (v: unknown): v is string => typeof v === "string";
const isNullable = <T>(v: unknown, is: (v: unknown) => v is T) => v === null || is(v);
const isNumber = (v: unknown): v is number => typeof v === "number";

// Validates exactly the fields runClaim reads; the document comes from a file or stdin.
function isCheck(c: any): c is CheckOutput {
  const legs = c.planned?.legs;
  const tracks = c.compensation?.tracks;
  return (
    isString(c.query?.date) &&
    isString(c.planned?.departure) &&
    isString(c.planned?.arrival) &&
    Array.isArray(legs) &&
    legs.length > 0 &&
    legs.every((l: any) => isString(l?.train) && isString(l?.from?.station?.name) && isString(l?.to?.station?.name)) &&
    isNullable(c.actualArrival, isString) &&
    isNullable(c.delayMinutes, isNumber) &&
    Array.isArray(c.trainsTaken) &&
    c.trainsTaken.every(isString) &&
    isString(c.compensation?.ticket) &&
    Array.isArray(tracks) &&
    tracks.every((t: any) => isString(t?.track) && (t.reached === null || typeof t.reached === "boolean"))
  );
}

const hhmm = (iso: string) => iso.slice(11, 16);

export async function runClaim(args: string[], deps: Pick<Deps, "readInput">): Promise<Result> {
  const v = parse(args, {
    check: { type: "string", default: "-" },
    format: { type: "string", default: "json" },
    force: { type: "boolean", default: false },
  });
  if (v.format !== "json" && v.format !== "text") throw new CliError("usage", "--format: expected json or text");
  const check = parseCheck(await readOrFail(deps, v.check, "--check"));

  const track = check.compensation.tracks.find((t) => t.track === "occasional-long-delay");
  const eligible = check.actualArrival !== null && track?.reached === true;
  if (!eligible && !v.force) {
    const why = check.actualArrival === null ? "actual arrival is unknown" : `delay of ${check.delayMinutes} min is below 60`;
    throw new CliError("claim_not_eligible", `not claiming: ${why}; pass --force to print the values anyway`, 3, {
      actualArrival: check.actualArrival,
      delayMinutes: check.delayMinutes,
    });
  }

  const legs = check.planned.legs;
  const form = {
    travelDate: check.query.date,
    from: legs[0]!.from.station.name,
    to: legs.at(-1)!.to.station.name,
    plannedDeparture: hhmm(check.planned.departure),
    plannedArrival: hhmm(check.planned.arrival),
    trains: trains(legs),
    trainsTaken: check.trainsTaken,
    actualArrival: check.actualArrival && hhmm(check.actualArrival),
    delayMinutes: check.delayMinutes,
    ticketType: check.compensation.ticket,
    track: "occasional-long-delay",
    claimDeadline: track?.claimDeadline ?? null,
    delayCertificateUrl: DELAY_CERTIFICATE_URL,
    compensationInfoUrl: COMPENSATION_URL_NL,
  };
  const warning = eligible ? undefined : "forced: this trip does not meet the 60-minute threshold or lacks an actual arrival";
  const output = { schema: "sncb-delay/claim@1", submit: SUBMIT, ...(warning ? { warning } : {}), form };
  if (v.format === "json") return { code: 0, output };

  const lines = [
    "My NMBS compensation form values (this tool never logs in or submits):",
    ...(warning ? [`WARNING: ${warning}`] : []),
    ...Object.entries(form).map(([key, value]) => `${key}: ${Array.isArray(value) ? value.join(" -> ") : (value ?? "unknown")}`),
    `submit: ${SUBMIT}`,
  ];
  return { code: 0, output: `${lines.join("\n")}\n` };
}

async function readOrFail(deps: Pick<Deps, "readInput">, pathOrDash: string, flag: string): Promise<string> {
  try {
    return await deps.readInput(pathOrDash);
  } catch (err) {
    throw new CliError("input_error", `${flag}: cannot read ${pathOrDash} (${(err as Error).message})`);
  }
}

async function readInput(pathOrDash: string): Promise<string> {
  if (pathOrDash !== "-") return readFile(pathOrDash, "utf8");
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) chunks.push(chunk as Buffer);
  return Buffer.concat(chunks).toString("utf8");
}

export const defaultDeps: Deps = { fetch: (url, init) => fetch(url, init), readInput };

export async function main(argv: string[], deps: Deps = defaultDeps): Promise<number> {
  const [command, ...rest] = argv;
  let result: Result;
  try {
    if (command === "check") result = await runCheck(rest, deps);
    else if (command === "claim") result = await runClaim(rest, deps);
    else if (command === undefined || command === "--help" || command === "-h" || command === "help") {
      process.stdout.write(USAGE);
      return command === undefined ? 1 : 0;
    } else throw new CliError("usage", `unknown command ${JSON.stringify(command)}; run sncb-delay --help`);
  } catch (err) {
    if (!(err instanceof CliError)) throw err;
    result = { code: err.exitCode, output: { error: { code: err.code, message: err.message, ...err.details } } };
  }
  process.stdout.write(typeof result.output === "string" ? result.output : `${JSON.stringify(result.output, null, 2)}\n`);
  return result.code;
}
