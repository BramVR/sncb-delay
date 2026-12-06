import { CliError } from "./errors.ts";
import type { Journey, Minutes, Stop } from "./evaluate.ts";
import type { Evidence, InfrabelSource } from "./history.ts";

export type TrainActuals = { arrivalDelay?: Minutes; departureDelay?: Minutes };

export type ManualActuals = {
  label: string;
  trains: Map<string, TrainActuals>;
  canceled: Set<string>;
  observedArrival: string | null;
};

export type ActualsSource = { kind: "irail"; url: string } | { kind: "manual"; label: string } | InfrabelSource;

export type ActualsStatus = {
  available: boolean;
  sources: ActualsSource[];
  tried: { source: string; result: string }[];
  // Official Infrabel records behind each train taken (cached dates only).
  evidence: Evidence[];
};

const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/;

export function trainKey(train: string): string {
  return train.replace(/\s+/g, "").toUpperCase();
}

function invalid(message: string): never {
  throw new CliError("invalid_actuals", message);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function onlyKeys(obj: Record<string, unknown>, allowed: string[], where: string): void {
  for (const key of Object.keys(obj)) {
    if (!allowed.includes(key)) invalid(`${where}: unknown key "${key}" (allowed: ${allowed.join(", ")})`);
  }
}

const MAX_DELAY = 24 * 60;

function minutes(value: unknown, where: string): Minutes {
  if (typeof value !== "number" || !Number.isInteger(value) || Math.abs(value) > MAX_DELAY) {
    invalid(`${where}: expected whole minutes between -${MAX_DELAY} and ${MAX_DELAY}, got ${JSON.stringify(value)}`);
  }
  return value;
}

export function parseObservedArrival(value: unknown, where: string): string {
  if (typeof value !== "string" || !HHMM.test(value)) invalid(`${where}: expected HH:MM, got ${JSON.stringify(value)}`);
  return value;
}

export function parseActualsFile(text: string): ManualActuals {
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (err) {
    invalid(`actuals: not valid JSON (${(err as Error).message})`);
  }
  if (!isRecord(raw)) invalid("actuals: expected a JSON object");
  onlyKeys(raw, ["source", "trains", "canceled", "observedArrival"], "actuals");

  const actuals: ManualActuals = { label: "manual actuals file", trains: new Map(), canceled: new Set(), observedArrival: null };
  if (raw.source !== undefined) {
    if (typeof raw.source !== "string" || raw.source.trim() === "") invalid("actuals.source: expected a non-empty string");
    actuals.label = raw.source;
  }
  if (raw.trains !== undefined) {
    if (!isRecord(raw.trains)) invalid("actuals.trains: expected an object keyed by train");
    for (const [train, value] of Object.entries(raw.trains)) {
      const where = `actuals.trains["${train}"]`;
      if (!isRecord(value)) invalid(`${where}: expected an object`);
      onlyKeys(value, ["arrivalDelay", "departureDelay"], where);
      const entry: TrainActuals = {};
      if (value.arrivalDelay !== undefined) entry.arrivalDelay = minutes(value.arrivalDelay, `${where}.arrivalDelay`);
      if (value.departureDelay !== undefined) entry.departureDelay = minutes(value.departureDelay, `${where}.departureDelay`);
      actuals.trains.set(trainKey(train), entry);
    }
  }
  if (raw.canceled !== undefined) {
    if (!Array.isArray(raw.canceled) || raw.canceled.some((t) => typeof t !== "string")) {
      invalid("actuals.canceled: expected an array of train names");
    }
    for (const train of raw.canceled as string[]) actuals.canceled.add(trainKey(train));
  }
  if (raw.observedArrival !== undefined) actuals.observedArrival = parseObservedArrival(raw.observedArrival, "actuals.observedArrival");
  return actuals;
}

export function mergeFlags(base: ManualActuals | null, delays: string[], observedArrival: string | undefined): ManualActuals | null {
  if (delays.length === 0 && observedArrival === undefined) return base;
  const merged: ManualActuals = base ?? { label: "--delay/--observed-arrival flags", trains: new Map(), canceled: new Set(), observedArrival: null };
  for (const flag of delays) {
    const match = /^(.+?)=(-?\d+)$/.exec(flag.trim());
    if (!match) invalid(`--delay: expected "TRAIN=MINUTES", got ${JSON.stringify(flag)}`);
    const key = trainKey(match[1]!);
    merged.trains.set(key, { ...merged.trains.get(key), arrivalDelay: minutes(Number(match[2]), "--delay") });
  }
  if (observedArrival !== undefined) merged.observedArrival = parseObservedArrival(observedArrival, "--observed-arrival");
  return merged;
}

export function applyActuals(journey: Journey, manual: ManualActuals | null, matched: Map<string, string>): Journey {
  if (!manual) return journey;
  return {
    legs: journey.legs.map((leg) => {
      const key = trainKey(leg.train);
      const train = manual.trains.get(key);
      const canceled = manual.canceled.has(key);
      if (!train && !canceled) return leg;
      matched.set(key, leg.train);
      const stop = (s: Stop, delay: number | undefined): Stop =>
        delay === undefined ? { ...s, canceled: s.canceled || canceled } : { station: s.station, planned: s.planned, delay, canceled: s.canceled || canceled };
      return { ...leg, from: stop(leg.from, train?.departureDelay), to: stop(leg.to, train?.arrivalDelay) };
    }),
  };
}

export function unmatchedTrains(manual: ManualActuals | null, matched: Map<string, string>): string[] {
  if (!manual) return [];
  return [...manual.trains.keys(), ...manual.canceled].filter((key) => !matched.has(key));
}
