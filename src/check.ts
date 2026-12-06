import { type ActualsSource, type ActualsStatus, applyActuals, type ManualActuals, trainKey, unmatchedTrains } from "./actuals.ts";
import { CliError } from "./errors.ts";
import { type Alternative, type ArrivalBasis, evaluate, type FindAlternatives, type Journey, type Leg, type MissedConnection } from "./evaluate.ts";
import { type Day, day as dayModel, type Evidence } from "./history.ts";
import { expectedPublication, INFRABEL_ATTRIBUTION, type Stations, stations } from "./infrabel.ts";
import type { Connections, IrailClient } from "./irail.ts";
import { COMPENSATION_URL_NL, compensation, DELAY_CERTIFICATE_URL, type TicketType, trackRule } from "./rules.ts";
import { readDay, readPoints } from "./store.ts";
import { addDays, brusselsInstants, brusselsToEpoch, fromIso, inRepeatedHour, localDate, localTime, MINUTE, toIso } from "./time.ts";

export const IRAIL_ATTRIBUTION = {
  data: "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
  license: "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)",
};

export type CheckQuery = {
  date: string;
  from: string;
  to: string;
  dep: string;
  ticket: TicketType;
  price?: number;
  minTransfer: number;
  offline: boolean;
  manual: ManualActuals | null;
};

export type PlannedBasis = "irail" | "irail-timetable" | "infrabel-planned";

// Whether the delay may be taken as proof. Any reason makes it not definite: scan reports the day
// unknown and claim refuses without --force. nextSteps say how to settle it.
export type Certainty = { definite: boolean; reasons: string[]; nextSteps: string[] };

// Which rules computed a check@1 document, so claim can trust its certainty. 2: the store reads actual
// times in the repeated autumn hour as missing. Documents without it predate that (see certaintyOfSaved).
export const RULES_VERSION = 2;

export type CheckOutput = {
  schema: "sncb-delay/check@1";
  rulesVersion: typeof RULES_VERSION;
  query: Omit<CheckQuery, "manual" | "price"> & { priceEur?: number };
  planned: { basis: PlannedBasis; departure: string; arrival: string; legs: Leg[] };
  actuals: ActualsStatus;
  actualArrival: string | null;
  arrivalBasis: ArrivalBasis | null;
  delayMinutes: number | null;
  delaySeconds: number | null;
  certainty: Certainty;
  missedConnections: MissedConnection[];
  fastestAlternative: Alternative | null;
  fasterIfOnTime: Alternative | null;
  trainsTaken: string[];
  compensation: ReturnType<typeof compensation>;
  attribution: { data: string; license: string }[];
  notes: string[];
};

export type CheckContext = {
  irail: IrailClient;
  now: () => number;
  day(date: string): Promise<Day | null>;
};

export function checkContext(irail: IrailClient, store: string, now: () => number): CheckContext {
  let places: Promise<Stations> | undefined;
  return {
    irail,
    now,
    async day(date) {
      const data = await readDay(store, date);
      if (!data) return null;
      places ??= readPoints(store).then((points) => {
        if (!points) throw new CliError("store_error", `${store} has day files but no points.json; run sncb-delay ingest with --refresh-points`);
        return stations(points);
      });
      return dayModel(data, await places);
    },
  };
}

const trains = (legs: Leg[]) => legs.map((leg) => leg.train);
const NEAR_THRESHOLD_S = 120;

function irailResult(c: Connections, offline: boolean): string {
  if (offline) return "skipped realtime (--offline); timetable only";
  return c.realtime
    ? "realtime present"
    : "no realtime: every delay is 0 and nothing is canceled (iRail reports 0 for missing data)";
}

function noMatch(q: CheckQuery, nearest: Journey[]): CliError {
  return new CliError("no_matching_departure", `no connection from ${q.from} to ${q.to} departs at ${q.dep} on ${q.date}`, 2, {
    nearest: nearest.map((j) => ({ departure: localTime(fromIso(j.legs[0]!.from.planned)), trains: trains(j.legs) })),
  });
}

// On the autumn change a wall-clock --dep names two instants. Two departures at different instants are
// two trips; response order must never pick one.
function ambiguousDeparture(q: CheckQuery, journeys: Journey[]): CliError {
  const departures = journeys
    .map((j) => ({ departure: j.legs[0]!.from.planned, utcOffset: j.legs[0]!.from.planned.slice(19), trains: trains(j.legs) }))
    .sort((a, b) => fromIso(a.departure) - fromIso(b.departure));
  const list = departures.map((d) => `${d.departure.slice(11, 19)}${d.utcOffset} (${d.trains.join(" + ")})`).join(" and ");
  return new CliError(
    "ambiguous_departure",
    `--dep ${q.dep} on ${q.date} falls in the hour repeated by the autumn clock change, and departures at both instants match: ${list}; sncb-delay cannot tell which one the traveller took`,
    2,
    { departures, nextSteps: [`Get the delay certificate for the train you took (${DELAY_CERTIFICATE_URL}, about 7 days back).`] },
  );
}

// One journey per UTC offset, or none; the same wall minute at two offsets is ambiguous.
function single(q: CheckQuery, journeys: Journey[]): Journey | null {
  if (journeys.length > 1) throw ambiguousDeparture(q, journeys);
  return journeys[0] ?? null;
}

// The store holds only trains that ran, so without the iRail timetable a missing departure may be a
// canceled train rather than one that was never scheduled.
function itineraryUnknown(q: CheckQuery, irailFailure: string, nearest: Journey[]): CliError {
  return new CliError(
    "itinerary_unknown",
    `iRail failed (${irailFailure}) and no train in the Infrabel data for ${q.date} left ${q.from} for ${q.to} at ${q.dep}; a train canceled that day is absent from Infrabel data, so the planned itinerary is unknown`,
    1,
    {
      nearest: nearest.map((j) => ({ departure: localTime(fromIso(j.legs[0]!.from.planned)), trains: trains(j.legs) })),
      nextSteps: [
        "Rerun when iRail is reachable: its timetable tells a canceled train from one that never ran at that time.",
        `Get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and rerun with --actuals FILE or --observed-arrival HH:MM.`,
      ],
    },
  );
}

// Where official actuals for a past date come from, when the store does not have it yet.
export function ingestAdvice(date: string, nowMs: number): string | null {
  const today = localDate(nowMs);
  if (date >= today) return null;
  const month = date.slice(0, 7);
  const expected = expectedPublication(month);
  const advice: string[] = [];
  if (date === addDays(today, -1)) advice.push("Run `sncb-delay ingest --yesterday` to load official Infrabel actuals for yesterday, then rerun.");
  advice.push(
    today < expected
      ? `Infrabel publishes ${month} around ${expected}; then \`sncb-delay ingest --month ${month}\` covers this date.`
      : `Run \`sncb-delay ingest --month ${month}\` to load official Infrabel actuals for this date, then rerun.`,
  );
  return advice.join(" ");
}

// Official times have seconds; NMBS may round a delay a few seconds from a threshold differently.
function nearThreshold(planned: string, actual: string, delaySeconds: number, thresholds: number[]): string | null {
  const threshold = thresholds.find((t) => Math.abs(delaySeconds - t * 60) <= NEAR_THRESHOLD_S);
  if (threshold === undefined) return null;
  const late = `${Math.floor(delaySeconds / 60)} min ${delaySeconds % 60} s`;
  return `Official arrival ${actual.slice(11, 19)} against planned ${planned.slice(11, 19)}: ${late} late, within 2 minutes of the ${threshold}-minute threshold. delayMinutes counts whole minutes down; NMBS's own rounding may differ.`;
}

// The store holds only trains that ran, so a plan derived from it cannot see a canceled train (2026-11-24:
// 72 s measured, 16 min 12 s real), and without the timetable even the first train may not be the
// traveller's: the planned itinerary itself, and so any delay against it, is unproven in both directions.
const DERIVED_PLAN_STEP = `Rerun when the iRail timetable has this departure, or get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back).`;
const DERIVED_PLAN_NOTE = `The itinerary was derived from Infrabel data, not the timetable: Infrabel holds only trains that ran, so a canceled train is invisible and the traveller's planned trains may differ. The planned and actual arrivals and the delay above are not proof, neither as a delay nor as a lower bound. ${DERIVED_PLAN_STEP}`;

export const CERTIFICATE_STEP = `Get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and run check with manual actuals.`;

// 0: under 30 minutes, 1: 30-59, 2: 60 or more.
const band = (minutes: number) =>
  minutes >= trackRule("occasional-long-delay").thresholdMinutes ? 2 : minutes >= trackRule("frequent-delays").thresholdMinutes ? 1 : 0;

type Measured = Pick<CheckOutput, "actualArrival" | "delayMinutes" | "fastestAlternative" | "fasterIfOnTime"> & {
  date: string;
  basis: PlannedBasis;
  plannedArrival: string;
  unusable: string[];
  observed: { arrival: string; label: string } | null;
};

// The one place that decides whether a result is proof; scan and claim only read it.
function certaintyOf(m: Measured): Certainty {
  const reasons: string[] = [];
  const steps = new Set<string>();
  // Without the timetable the itinerary itself is a guess (see DERIVED_PLAN_NOTE): no delay on it is proof.
  if (m.basis === "infrabel-planned") {
    reasons.push(
      `iRail timetable unavailable for this departure: the itinerary was derived from Infrabel data, which cannot show a canceled train or tell which train the traveller was planned on${m.delayMinutes === null ? "" : ` (measured ${m.delayMinutes} min against it, not proof)`}`,
    );
    steps.add(DERIVED_PLAN_STEP);
  }
  // Trains the arrival rests on without an actual: the reroute's assumed arrivals, and those of a faster
  // unverified route when it would land in another delay band.
  if (m.actualArrival !== null && m.delayMinutes !== null) {
    const assumed = new Set(m.fastestAlternative?.assumedOnTime ?? []);
    const faster = m.fasterIfOnTime;
    if (faster && band(Math.floor((fromIso(faster.arrival) - fromIso(m.plannedArrival)) / 60_000)) !== band(m.delayMinutes)) {
      for (const train of faster.assumedOnTime) assumed.add(train);
    }
    if (assumed.size) {
      const names = [...assumed].join(", ");
      reasons.push(`the computed arrival (${localTime(fromIso(m.actualArrival))}) assumes ${names} ran on time: no actual time for them on ${m.date}`);
      steps.add(`${CERTIFICATE_STEP} Or rerun check with --delay "TRAIN=MIN" for ${names}.`);
    }
  }
  // Missing official times are never estimated; a route through one could have been faster.
  if (m.unusable.length) {
    reasons.push(`the alternative search skipped stops with a planned time but no official one, so a faster route through them cannot be ruled out: ${m.unusable.join("; ")}`);
    steps.add(CERTIFICATE_STEP);
  }
  // A typed wall time in the repeated autumn hour names two instants an hour apart; check had to pick
  // one. Only one that decided the arrival counts. iRail and stored times are instants and need no such rule.
  if (m.observed && inRepeatedHour(fromIso(m.observed.arrival) / 1000)) {
    reasons.push(
      `the observed arrival ${m.observed.arrival.slice(11, 16)} (${m.observed.label}) falls in the hour repeated by the autumn clock change, so it names two instants an hour apart`,
    );
    steps.add(`Get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and rerun check with --delay "TRAIN=MIN" instead of an observed arrival.`);
  }
  return { definite: reasons.length === 0, reasons, nextSteps: [...steps] };
}

// Legs behind trainsTaken: the planned legs up to the reroute, then the alternative's legs.
function legsTaken(planned: Journey, trainsTaken: string[], alternative: Alternative | null): Leg[] {
  if (trainsTaken.length === 0) return [];
  const alt = alternative?.legs ?? [];
  return [...planned.legs.slice(0, trainsTaken.length - alt.length), ...alt];
}

// Manual values beat official records for the trains they name: mark each replaced record and say
// which official time gave way to which manual value.
function markOverrides(evidence: Evidence[], legs: Leg[], manual: ManualActuals): string[] {
  const notes: string[] = [];
  evidence.forEach((e, i) => {
    const leg = legs[i]!;
    const values = manual.trains.get(trainKey(leg.train));
    const sides = [
      ["departure", values?.departureDelay, leg.from.planned, e.boarding],
      ["arrival", values?.arrivalDelay, leg.to.planned, e.alighting],
    ] as const;
    for (const [side, delay, planned, record] of sides) {
      if (delay === undefined || !record) continue;
      record.overriddenBy = "manual";
      const time = toIso(fromIso(planned) + delay * 60_000).slice(11, 19);
      notes.push(`${leg.train} ${side} at ${record.station}: manual ${delay} min late (${time}) replaces the official ${record.actual.slice(11, 19)} (${manual.label}).`);
    }
  });
  return notes;
}

// The instants an observed wall time may name: on the travel date (both in the repeated autumn hour)
// and the next day. Checked before any request: a time in the spring gap on the day the trip reaches it
// (the travel date from --dep on, else the next day) does not exist.
function observedCandidates(q: CheckQuery, wall: string): number[] {
  const sameDay = brusselsInstants(q.date, wall);
  const nextDay = brusselsInstants(addDays(q.date, 1), wall);
  if ((wall >= q.dep ? sameDay : nextDay).length === 0) {
    throw new CliError("invalid_actuals", `observed arrival ${wall} does not exist in Belgium on that date (DST change)`);
  }
  return [...sameDay, ...nextDay];
}

const MAX_OBSERVED_OFF_PLAN_MS = 12 * 3600_000;

// The candidate nearest the selected journey's planned arrival. Never ordered from a departure: --dep
// may name another instant than the train's (02:50+01:00 for 02:50+02:00), and an HH:MM read against a
// departure with seconds (17:10:20) rolled 17:10 to the next day. It cannot precede the planned departure's
// minute, but may precede the train's actual one: the traveller could take any later train instead.
function observedInstant(wall: string, candidates: number[], journey: Journey): string {
  const first = journey.legs[0]!;
  const plannedArrival = fromIso(journey.legs.at(-1)!.to.planned);
  const off = (ms: number) => Math.abs(ms - plannedArrival);
  const at = candidates.reduce((best, ms) => (off(ms) < off(best) ? ms : best));
  if (off(at) > MAX_OBSERVED_OFF_PLAN_MS) {
    throw new CliError("invalid_actuals", `observed arrival ${wall} is not within 12 hours of the planned arrival ${toIso(plannedArrival).slice(11)}`);
  }
  const due = Math.floor(fromIso(first.from.planned) / MINUTE) * MINUTE;
  if (at < due) {
    throw new CliError(
      "invalid_actuals",
      `observed arrival ${wall} (${toIso(at).slice(11)}, nearest the planned arrival) is before the train was due to leave ${first.from.station.name} at ${toIso(due).slice(11)}`,
    );
  }
  return toIso(at);
}

export async function checkTrip(q: CheckQuery, ctx: CheckContext): Promise<CheckOutput> {
  const depMs = brusselsToEpoch(q.date, q.dep);
  if (localTime(depMs) !== q.dep) throw new CliError("usage", `--dep: ${q.dep} does not exist on ${q.date} in Belgium (DST change)`);
  const observedWall = q.manual?.observedArrival ?? null;
  const candidates = observedWall === null ? [] : observedCandidates(q, observedWall);
  // By wall-clock minute, like the Infrabel plan: per UTC offset, the earliest planned arrival among
  // the journeys leaving in that minute, never response order.
  const leaves = (iso: string) => localTime(fromIso(iso)) === q.dep && localDate(fromIso(iso)) === q.date;
  const arrival = (j: Journey) => fromIso(j.legs.at(-1)!.to.planned);
  const matches = (c: Connections) => {
    const byOffset = new Map<string, Journey>();
    for (const j of c.journeys) {
      const at = j.legs[0]!.from.planned;
      const best = byOffset.get(at.slice(19));
      if (leaves(at) && (!best || arrival(j) < arrival(best))) byOffset.set(at.slice(19), j);
    }
    return single(q, [...byOffset.values()]);
  };

  const matched = new Map<string, string>();
  const notes: string[] = [];
  const sources: ActualsSource[] = [];
  const tried: ActualsStatus["tried"] = [];
  const responses: { label: string; connections: Connections }[] = [];
  // Stops the cached alternative search skipped for lack of an official time.
  const unusable = new Set<string>();
  const day = await ctx.day(q.date);
  let basis: PlannedBasis;
  let planned: Journey;
  let findAlternatives: FindAlternatives;

  if (day) {
    // Official actuals beat iRail realtime; iRail only supplies the timetable itinerary.
    let found: Connections | null = null;
    let journey: Journey | null = null;
    let irailFailure: string | null = null;
    try {
      found = await ctx.irail.connections(q.from, q.to, depMs, false);
      journey = matches(found);
    } catch (err) {
      if (!(err instanceof CliError) || err.code !== "irail_error") throw err;
      irailFailure = err.message;
    }
    tried.push({ source: "infrabel", result: `${day.data.dataset}: ${day.data.trains.length} trains on ${q.date}` });
    tried.push({ source: "irail timetable", result: irailFailure ?? (journey ? "planned itinerary found" : `no connection departs at ${q.dep}`) });
    if (found) responses.push({ label: "irail timetable", connections: found });
    if (journey) {
      basis = "irail-timetable";
      notes.push(`Planned itinerary from the iRail timetable; actuals from Infrabel (${day.data.dataset}).`);
    } else {
      const from = day.places.resolve(q.from, "--from");
      const to = day.places.resolve(q.to, "--to");
      journey = single(q, day.planned(from.ptcar, to.ptcar, q.date, q.dep, q.minTransfer));
      if (!journey && irailFailure) throw itineraryUnknown(q, irailFailure, day.nearest(from.ptcar, to.ptcar, depMs, q.minTransfer));
      if (!journey) throw noMatch(q, found?.journeys.length ? found.journeys : day.nearest(from.ptcar, to.ptcar, depMs, q.minTransfer));
      basis = "infrabel-planned";
      const why = irailFailure ? `iRail failed (${irailFailure})` : `iRail has no connection departing at ${q.dep}`;
      notes.push(`Planned itinerary derived from Infrabel planned times because ${why}; actuals from Infrabel (${day.data.dataset}).`);
    }
    const overlaid = day.overlay(journey);
    notes.push(...overlaid.notes);
    planned = applyActuals(overlaid.journey, q.manual, matched);
    const dest = day.ptcarOf(planned.legs.at(-1)!.to.station);
    findAlternatives = async (stationId, readyAt) => {
      if (dest === null) return [];
      const found = day.alternatives(stationId, readyAt, dest, q.minTransfer);
      for (const stop of found.unusable) unusable.add(stop);
      return found.journeys.map((j) => applyActuals(j, q.manual, matched));
    };
    sources.push(day.source());
  } else {
    const found = await ctx.irail.connections(q.from, q.to, depMs, !q.offline);
    const journey = matches(found);
    if (!journey) throw noMatch(q, found.journeys);
    basis = "irail";
    responses.push({ label: "irail", connections: found });
    planned = applyActuals(journey, q.manual, matched);
    const destination = planned.legs.at(-1)!.to.station.id;
    findAlternatives = async (stationId, readyAt) => {
      const alt = await ctx.irail.connections(stationId, destination, readyAt, !q.offline);
      responses.push({ label: `irail alternatives from ${stationId} at ${localTime(readyAt)}`, connections: alt });
      return alt.journeys.map((j) => applyActuals(j, q.manual, matched));
    };
  }

  const first = planned.legs[0]!;
  const last = planned.legs.at(-1)!;
  const observedArrival = observedWall === null ? null : observedInstant(observedWall, candidates, planned);

  const ev = await evaluate(planned, { minTransfer: q.minTransfer, observedArrival }, findAlternatives);

  if (!day) {
    sources.push(...responses.filter((r) => r.connections.realtime).map((r): ActualsSource => ({ kind: "irail", url: r.connections.url })));
    tried.push(...responses.map((r) => ({ source: r.label, result: irailResult(r.connections, q.offline) })));
  }
  if (q.manual) {
    sources.push({ kind: "manual", label: q.manual.label });
    tried.push({ source: "manual", result: matched.size ? `applied to ${[...matched.values()].join(", ")}` : "matched no train" });
  }
  // A computed arrival still in the future rests on forecasts or timetable times, not actuals.
  const finished = ev.actualArrival !== null && fromIso(ev.actualArrival) <= ctx.now();
  const taken = legsTaken(planned, ev.trainsTaken, ev.fastestAlternative);
  const evidence = day ? day.evidence(taken) : [];
  if (day && q.manual) {
    notes.push(...markOverrides(evidence, taken, q.manual));
    notes.push("Manual actuals on a cached date only adjust trains the alternative search already found on official times; a train the official times rule out is never added back.");
  }
  const actuals: ActualsStatus = { available: finished, sources, tried, evidence };

  // min(observed, computed): only an observed arrival that won replaces the official record.
  const lastRecord = evidence.at(-1)?.alighting;
  if (observedArrival && ev.actualArrival) {
    if (fromIso(ev.actualArrival) !== fromIso(observedArrival)) {
      notes.push(`Observed arrival ${observedArrival.slice(11, 19)} (${q.manual!.label}) is later than the computed arrival ${ev.actualArrival.slice(11, 19)}, which is used.`);
    } else if (lastRecord && fromIso(ev.actualArrival) !== fromIso(lastRecord.actual)) {
      lastRecord.overriddenBy = "manual";
      notes.push(`Observed arrival ${ev.actualArrival.slice(11, 19)} (${q.manual!.label}) replaces the official ${lastRecord.actual.slice(11, 19)} of ${evidence.at(-1)!.train} at ${lastRecord.station}.`);
    }
  }
  if (ev.actualArrival !== null && !finished) {
    notes.push(`The journey has not finished yet (forecast arrival ${localTime(fromIso(ev.actualArrival))}); rerun after arrival.`);
  }
  if (ev.unknownActuals.length) notes.push(`Actual arrival delay unknown for: ${ev.unknownActuals.join(", ")}.`);
  if (!actuals.available) {
    const advice = day ? null : ingestAdvice(q.date, ctx.now());
    if (advice) notes.push(advice);
    notes.push(
      `Next steps: get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and rerun with --actuals FILE, --delay "TRAIN=MIN" or --observed-arrival HH:MM. Actuals are never guessed.`,
    );
  }
  if (ev.fasterIfOnTime) {
    notes.push(
      `If ${ev.fasterIfOnTime.assumedOnTime.join(", ")} ran on time, ${trains(ev.fasterIfOnTime.legs).join(" + ")} would have arrived at ${localTime(fromIso(ev.fasterIfOnTime.arrival))}; their actuals are unknown, so the delay above does not assume it. Compensation does not apply if that train was catchable and under 60 minutes late.`,
    );
  }
  if (day && finished && ev.delaySeconds !== null) {
    const note = nearThreshold(ev.plannedArrival, ev.actualArrival!, ev.delaySeconds, compensation(q.ticket, null, q.date).tracks.map((t) => t.thresholdMinutes));
    if (note) notes.push(note);
  }
  if (basis === "infrabel-planned") notes.push(DERIVED_PLAN_NOTE);
  if (ev.noAlternativeFrom) notes.push(`No catchable alternative found from ${ev.noAlternativeFrom.name}.`);
  const unmatched = unmatchedTrains(q.manual, matched);
  if (unmatched.length) notes.push(`Manual actuals matched no train on this journey or its alternatives: ${unmatched.join(", ")}.`);

  const actualArrival = finished ? ev.actualArrival : null;
  const delayMinutes = finished ? ev.delayMinutes : null;
  // An observed arrival later than the computed one decided nothing, whichever instant it names. A tie
  // counts as deciding: the wall time's other instant could be the earlier one.
  const decidingObserved = observedArrival !== null && ev.actualArrival !== null && fromIso(ev.actualArrival) === fromIso(observedArrival) ? observedArrival : null;
  const certainty = certaintyOf({
    date: q.date,
    basis,
    plannedArrival: ev.plannedArrival,
    actualArrival,
    delayMinutes,
    fastestAlternative: ev.fastestAlternative,
    fasterIfOnTime: ev.fasterIfOnTime,
    unusable: [...unusable],
    observed: decidingObserved === null ? null : { arrival: decidingObserved, label: q.manual!.label },
  });

  return {
    schema: "sncb-delay/check@1",
    rulesVersion: RULES_VERSION,
    query: {
      date: q.date,
      from: q.from,
      to: q.to,
      dep: q.dep,
      ticket: q.ticket,
      ...(q.price === undefined ? {} : { priceEur: q.price }),
      minTransfer: q.minTransfer,
      offline: q.offline,
    },
    planned: { basis, departure: first.from.planned, arrival: last.to.planned, legs: planned.legs },
    actuals,
    actualArrival,
    arrivalBasis: finished ? ev.arrivalBasis : null,
    delayMinutes,
    delaySeconds: finished ? ev.delaySeconds : null,
    certainty,
    missedConnections: ev.missedConnections,
    fastestAlternative: ev.fastestAlternative,
    fasterIfOnTime: ev.fasterIfOnTime,
    trainsTaken: ev.trainsTaken,
    compensation: compensation(q.ticket, delayMinutes, q.date, q.price),
    attribution: [...(responses.length ? [IRAIL_ATTRIBUTION] : []), ...(day ? [INFRABEL_ATTRIBUTION] : [])],
    notes,
  };
}

// The subset of a check result claim reads; `claim` validates exactly these fields. A document with
// rulesVersion always has certainty; one without may predate certainty and basis (see certaintyOfSaved).
export type ClaimableCheck = (
  | { rulesVersion: number; certainty: Pick<Certainty, "definite" | "reasons"> }
  | { rulesVersion?: undefined; certainty?: Pick<Certainty, "definite" | "reasons"> }
) & {
  query: { date: string };
  planned: { basis?: string; departure: string; arrival: string; legs: Leg[] };
  actualArrival: string | null;
  delayMinutes: number | null;
  trainsTaken: string[];
  compensation: { ticket: string; tracks: { track: string; reached: boolean | null; claimDeadline?: string }[] };
};

// Whether [fromS, toS] touches either instance of the repeated autumn hour. Offsets change on the UTC
// hour, so testing each UTC hour the window touches is exact.
function touchesRepeatedHour(fromS: number, toS: number): boolean {
  for (let hour = Math.floor(fromS / 3600) * 3600; hour <= toS; hour += 3600) if (inRepeatedHour(hour)) return true;
  return false;
}

// A document without certainty is definite only on a timetable itinerary: main's check@1 (349f23c)
// has no basis and always used iRail. A branch-era check with an Infrabel-derived itinerary predates
// the field but not the rule that such a result is no proof.
function savedCertainty(check: ClaimableCheck): Pick<Certainty, "definite" | "reasons"> {
  if (check.certainty) return check.certainty;
  const basis = check.planned.basis;
  if (basis === undefined || basis === "irail" || basis === "irail-timetable") return { definite: true, reasons: [] };
  return { definite: false, reasons: [`the itinerary was derived from Infrabel data (basis ${basis}), not the timetable, and the saved check predates certainty`] };
}

const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})$/;

// The trip's own times in a legacy document, in epoch ms, read field by field: free text such as a
// provenance label may hold an ISO string too. Only the claimed subset is validated, so a field that is
// missing or malformed is skipped.
function tripInstants(doc: any): number[] {
  const list = (v: unknown): any[] => (Array.isArray(v) ? v : []);
  const legs = (v: unknown) => list(v).flatMap((leg) => [leg?.from?.planned, leg?.to?.planned]);
  const route = (alt: any) => [alt?.arrival, ...legs(alt?.legs)];
  return [
    doc.planned.departure,
    doc.planned.arrival,
    ...legs(doc.planned.legs),
    doc.actualArrival,
    ...list(doc.missedConnections).flatMap((m) => [m?.plannedDeparture, m?.actualDeparture, m?.arrivedAt]),
    ...route(doc.fastestAlternative),
    ...route(doc.fasterIfOnTime),
    ...list(doc.actuals?.evidence).flatMap((e) => [e?.boarding?.planned, e?.boarding?.actual, e?.alighting?.planned, e?.alighting?.actual]),
  ]
    .filter((t): t is string => typeof t === "string" && INSTANT.test(t) && Number.isFinite(fromIso(t)))
    .map(fromIso);
}

// A current document is judged exactly as check computed it. A legacy one through the repeated autumn
// hour may rest on a train the old store ruled out by misplacing its times (02:01+02:00 for 02:01+01:00),
// which no field of the document shows; a rerun of check settles it. The window spans every time of the
// trip and starts no later than the departure's day: the traveller's own train leaving seconds early at
// 02:59:50+01:00, put an hour back, boarded them onto an earlier train, and a document can keep every time
// outside the hour (S 9503 at 03:01+01:00 for a 03:02+01:00 departure) with only an origin delay of -62 min.
// main (349f23c) read an observed HH:MM as the first instant after --dep, so 17:00 for a 17:10 departure
// was saved as the next day, 1,410 min late; a fresh check rejects anything over 12 h from the plan.
export function certaintyOfSaved(check: ClaimableCheck): Pick<Certainty, "definite" | "reasons"> {
  if (check.rulesVersion !== undefined && check.rulesVersion >= RULES_VERSION) return check.certainty;
  const saved = savedCertainty(check);
  const reasons = [...saved.reasons];
  if (check.actualArrival !== null && Math.abs(fromIso(check.actualArrival) - fromIso(check.planned.arrival)) > MAX_OBSERVED_OFF_PLAN_MS) {
    reasons.push("observed arrival more than 12 h from the plan; rerun check");
  }
  const dayStart = brusselsToEpoch(localDate(fromIso(check.planned.departure)), "00:00");
  const [start, end] = tripInstants(check).reduce(([lo, hi], t) => [Math.min(lo, t), Math.max(hi, t)], [dayStart, -Infinity]);
  if (touchesRepeatedHour(start / 1000, end / 1000)) {
    reasons.push("the trip is on the day of the autumn clock change, at or after its repeated hour, and was computed before the clock-change fix; rerun check");
  }
  return reasons.length === saved.reasons.length ? saved : { definite: false, reasons };
}

const hhmm = (iso: string) => iso.slice(11, 16);

export function claimForm(check: ClaimableCheck) {
  const legs = check.planned.legs;
  const track = check.compensation.tracks.find((t) => t.track === "occasional-long-delay");
  return {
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
}
