import { readFile } from "node:fs/promises";
import { homedir } from "node:os";
import { type ParseArgsOptionsConfig, parseArgs } from "node:util";
import { mergeFlags, parseActualsFile } from "./actuals.ts";
import { type ClaimableCheck, certaintyOfSaved, checkContext, checkTrip, claimForm } from "./check.ts";
import { CliError } from "./errors.ts";
import { type IngestSource, ingest } from "./ingest.ts";
import { createIrailClient, type FetchLike } from "./irail.ts";
import { TICKET_TYPES, type TicketType } from "./rules.ts";
import { scan, WEEKDAYS, type Weekday } from "./scan.ts";
import { defaultStoreDir } from "./store.ts";
import { addDays, isCalendarDate } from "./time.ts";

export type Deps = {
  fetch: FetchLike;
  readInput: (pathOrDash: string) => Promise<string>;
  minIntervalMs?: number;
  now?: () => number;
  // Store used when --store is absent; defaults to SNCB_DELAY_STORE or the platform data dir.
  storeDir?: string;
};

export type Result = { code: number; output: unknown };

const SUBMIT = "manual: log in to My NMBS and paste these values";
const DATE = /^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/;
const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/;

const USAGE = `sncb-delay: check SNCB/NMBS train delays and prepare compensation claims (JSON output)

Usage:
  sncb-delay check --date YYYY-MM-DD --from STATION --to STATION --dep HH:MM
                   [--ticket ${TICKET_TYPES.join("|")}] [--price EUR]
                   [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                   [--min-transfer MIN] [--offline] [--store DIR]
  sncb-delay claim [--check FILE|-] [--format json|text] [--force]
  sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay scan --from STATION --to STATION --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD
                  [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR]
                  [--min-transfer MIN] [--store DIR]

Store: --store DIR, else $SNCB_DELAY_STORE, else the platform data dir (sncb-delay).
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

function checkFlags(v: { ticket?: string; price?: string; "min-transfer"?: string }) {
  const ticket = v.ticket as TicketType;
  if (!TICKET_TYPES.includes(ticket)) throw new CliError("usage", `--ticket: expected one of ${TICKET_TYPES.join(", ")}`);
  const price = number(v.price, "--price", (n) => Number.isFinite(n) && n >= 0);
  const minTransfer = number(v["min-transfer"], "--min-transfer", (n) => Number.isInteger(n) && n >= 0) ?? 2;
  return { ticket, ...(price === undefined ? {} : { price }), minTransfer };
}

function calendarDate(value: string | undefined, flag: string): string {
  const date = required(value, flag, DATE);
  if (!isCalendarDate(date)) throw new CliError("usage", `${flag}: no such calendar date ${JSON.stringify(date)}`);
  return date;
}

function context(deps: Deps, store: string | undefined) {
  const now = deps.now ?? Date.now;
  const irail = createIrailClient({ fetch: deps.fetch, minIntervalMs: deps.minIntervalMs, now });
  return checkContext(irail, resolveStore(store, deps), now);
}

function resolveStore(flag: string | undefined, deps: Deps): string {
  return flag ?? deps.storeDir ?? defaultStoreDir(process.env, process.platform, homedir());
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
    store: { type: "string" },
  });
  const date = calendarDate(v.date, "--date");
  const from = required(v.from, "--from");
  const to = required(v.to, "--to");
  const dep = required(v.dep, "--dep", HHMM);
  const flags = checkFlags(v);
  const fromFile = v.actuals === undefined ? null : parseActualsFile(await readOrFail(deps, v.actuals, "--actuals"));
  const manual = mergeFlags(fromFile, v.delay, v["observed-arrival"]);
  const output = await checkTrip({ date, from, to, dep, ...flags, offline: v.offline, manual }, context(deps, v.store));
  return { code: 0, output };
}

const MONTH = /^\d{4}-(0[1-9]|1[0-2])$/;

export async function runIngest(args: string[], deps: Deps): Promise<Result> {
  const v = parse(args, {
    month: { type: "string" },
    yesterday: { type: "boolean", default: false },
    file: { type: "string" },
    store: { type: "string" },
    "refresh-points": { type: "boolean", default: false },
  });
  if ((v.month === undefined) === !v.yesterday) throw new CliError("usage", "ingest: pass exactly one of --month YYYY-MM or --yesterday");
  const file = v.file === undefined ? {} : { file: required(v.file, "--file") };
  const source: IngestSource = v.yesterday ? { kind: "yesterday", ...file } : { kind: "month", month: required(v.month, "--month", MONTH), ...file };
  const output = await ingest(source, resolveStore(v.store, deps), { fetch: deps.fetch, now: deps.now ?? Date.now }, v["refresh-points"]);
  return { code: 0, output };
}

const MAX_SCAN_DAYS = 366;

export async function runScan(args: string[], deps: Deps): Promise<Result> {
  const v = parse(args, {
    from: { type: "string" },
    to: { type: "string" },
    dep: { type: "string" },
    since: { type: "string" },
    until: { type: "string" },
    weekdays: { type: "string", default: WEEKDAYS.join(",") },
    ticket: { type: "string", default: "single" },
    price: { type: "string" },
    "min-transfer": { type: "string", default: "2" },
    store: { type: "string" },
  });
  const from = required(v.from, "--from");
  const to = required(v.to, "--to");
  const dep = required(v.dep, "--dep", HHMM);
  const since = calendarDate(v.since, "--since");
  const until = calendarDate(v.until, "--until");
  if (since > until) throw new CliError("usage", "--since must not be after --until");
  if (addDays(since, MAX_SCAN_DAYS - 1) < until) throw new CliError("usage", `scan spans at most ${MAX_SCAN_DAYS} days`);
  const weekdays = v.weekdays.split(",").map((d) => d.trim().toLowerCase());
  const bad = weekdays.filter((d) => !(WEEKDAYS as readonly string[]).includes(d));
  if (bad.length || weekdays.length === 0) throw new CliError("usage", `--weekdays: expected a comma list of ${WEEKDAYS.join(",")}`);
  const output = await scan({ from, to, dep, since, until, weekdays: weekdays as Weekday[], ...checkFlags(v) }, context(deps, v.store));
  return { code: 0, output };
}

function parseCheck(text: string): ClaimableCheck {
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
const isInstant = (v: unknown): v is string => isString(v) && Number.isFinite(Date.parse(v));
const isRecord = (r: any) => r === null || isInstant(r?.actual);

// Validates exactly the fields runClaim reads; the document comes from a file or stdin.
function isCheck(c: any): c is ClaimableCheck {
  const legs = c.planned?.legs;
  const tracks = c.compensation?.tracks;
  return (
    isString(c.query?.date) &&
    (c.certainty === undefined || (typeof c.certainty?.definite === "boolean" && Array.isArray(c.certainty.reasons) && c.certainty.reasons.every(isString))) &&
    (c.planned?.basis === undefined || isString(c.planned.basis)) &&
    isString(c.planned?.departure) &&
    isString(c.planned?.arrival) &&
    Array.isArray(legs) &&
    legs.length > 0 &&
    legs.every((l: any) => isString(l?.train) && isString(l?.from?.station?.name) && isString(l?.to?.station?.name)) &&
    (c.actuals?.evidence === undefined || (Array.isArray(c.actuals.evidence) && c.actuals.evidence.every((e: any) => isRecord(e?.boarding) && isRecord(e?.alighting)))) &&
    isNullable(c.actualArrival, isInstant) &&
    isNullable(c.delayMinutes, isNumber) &&
    Array.isArray(c.trainsTaken) &&
    c.trainsTaken.every(isString) &&
    isString(c.compensation?.ticket) &&
    Array.isArray(tracks) &&
    tracks.every((t: any) => isString(t?.track) && (t.reached === null || typeof t.reached === "boolean"))
  );
}

export async function runClaim(args: string[], deps: Pick<Deps, "readInput">): Promise<Result> {
  const v = parse(args, {
    check: { type: "string", default: "-" },
    format: { type: "string", default: "json" },
    force: { type: "boolean", default: false },
  });
  if (v.format !== "json" && v.format !== "text") throw new CliError("usage", "--format: expected json or text");
  const check = parseCheck(await readOrFail(deps, v.check, "--check"));

  const track = check.compensation.tracks.find((t) => t.track === "occasional-long-delay");
  const certainty = certaintyOfSaved(check);
  const why = [
    ...(check.actualArrival === null ? ["actual arrival is unknown"] : track?.reached !== true ? [`delay of ${check.delayMinutes} min is below 60`] : []),
    ...(certainty.definite ? [] : [`the result is not definite: ${certainty.reasons.join("; ")}`]),
  ].join("; ");
  if (why && !v.force) {
    throw new CliError("claim_not_eligible", `not claiming: ${why}; pass --force to print the values anyway`, 3, {
      actualArrival: check.actualArrival,
      delayMinutes: check.delayMinutes,
      certainty,
    });
  }

  const form = claimForm(check);
  const warning = why ? `forced: ${why}` : undefined;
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
    else if (command === "ingest") result = await runIngest(rest, deps);
    else if (command === "scan") result = await runScan(rest, deps);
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
