import { fromIso, MINUTE, toIso } from "./time.ts";

// Delays are minutes; Infrabel-backed stops carry fractional minutes (exact seconds / 60), iRail and
// manual actuals whole minutes.
export type Minutes = number;
export type StationRef = { id: string; name: string };
// forecast: the stop has not happened yet, so `delay` is a prediction, never an actual.
export type Stop = { station: StationRef; planned: string; delay: Minutes | null; canceled: boolean; forecast?: boolean };
export type Leg = { train: string; vehicleId: string; from: Stop; to: Stop };
export type Journey = { legs: Leg[] };

export type FindAlternatives = (fromStationId: string, readyAt: number) => Promise<Journey[]>;

export type MissedConnection = {
  atStation: StationRef;
  train: string;
  plannedDeparture: string;
  actualDeparture: string | null;
  arrivedAt: string;
  reason: "missed" | "canceled";
};

export type Alternative = { legs: Leg[]; arrival: string; assumedOnTime: string[] };

export type ArrivalBasis = "computed" | "observed" | "min(observed, computed)";

export type Evaluation = {
  plannedArrival: string;
  actualArrival: string | null;
  arrivalBasis: ArrivalBasis | null;
  delayMinutes: Minutes | null;
  delaySeconds: number | null;
  missedConnections: MissedConnection[];
  fastestAlternative: Alternative | null;
  fasterIfOnTime: Alternative | null;
  trainsTaken: string[];
  unknownActuals: string[];
  noAlternativeFrom: StationRef | null;
};

export type EvaluateOptions = { minTransfer: Minutes; observedArrival: string | null };

const MAX_DEPTH = 2;
// Search alternatives from a bit before the traveller is ready: an earlier train running late can still be caught.
const LOOKBACK_MIN = 30;

type Boarding = { index: number; station: StationRef; readyAt: number; transfer: Minutes };

type Trip = {
  arrival: number | null;
  taken: Leg[];
  missed: MissedConnection[];
  alternative: { legs: Leg[]; arrival: number; assumedOnTime: Set<string> } | null;
  unknown: string[];
  assumedArrivals: Set<string>;
  stranded: StationRef | null;
  boardings: Boarding[];
};

type Walk = {
  findAlternatives: FindAlternatives;
  minTransfer: Minutes;
};

// Rounded to whole ms: a fractional-minute delay (seconds / 60) times MINUTE is off by float error.
const late = (planned: string, delay: Minutes) => fromIso(planned) + Math.round(delay * MINUTE);

export function departureTime(leg: Leg): number {
  return late(leg.from.planned, leg.from.delay ?? 0);
}

// Transfer rule: a leg is catchable iff it runs and the traveller is on the platform
// minTransfer minutes before its actual departure. At the origin no transfer time applies.
// An unknown departure delay is taken as on time: a late departure only makes a caught train easier to catch.
function catchable(leg: Leg, readyAt: number, transfer: Minutes): boolean {
  return !leg.from.canceled && !leg.to.canceled && readyAt + transfer * MINUTE <= departureTime(leg);
}

async function travel(
  legs: Leg[],
  start: number,
  atOrigin: boolean,
  depth: number,
  walk: Walk,
): Promise<Trip> {
  const trip: Trip = {
    arrival: null,
    taken: [],
    missed: [],
    alternative: null,
    unknown: [],
    assumedArrivals: new Set(),
    stranded: null,
    boardings: [],
  };
  let readyAt = start;

  for (const [i, leg] of legs.entries()) {
    const transfer = i === 0 && atOrigin ? 0 : walk.minTransfer;
    const canceled = leg.from.canceled || leg.to.canceled;
    if (!catchable(leg, readyAt, transfer)) {
      trip.missed.push({
        atStation: leg.from.station,
        train: leg.train,
        plannedDeparture: leg.from.planned,
        actualDeparture: canceled || leg.from.delay === null || leg.from.forecast ? null : toIso(departureTime(leg)),
        arrivedAt: toIso(readyAt),
        reason: canceled ? "canceled" : "missed",
      });
      if (depth >= MAX_DEPTH) return trip;
      const best = earliest(await alternatives(leg.from.station, readyAt, transfer, depth, walk));
      if (!best) {
        trip.stranded = leg.from.station;
        return trip;
      }
      trip.arrival = best.arrival;
      trip.missed.push(...best.missed);
      for (const train of best.assumedArrivals) trip.assumedArrivals.add(train);
      trip.alternative = { legs: best.taken, arrival: best.arrival!, assumedOnTime: new Set(best.assumedArrivals) };
      trip.taken.push(...best.taken);
      return trip;
    }
    trip.boardings.push({ index: i, station: leg.from.station, readyAt, transfer });

    let arrivalDelay = leg.to.delay;
    if (arrivalDelay === null || leg.to.forecast) {
      // Planned itinerary: never invent an arrival. Alternatives: use the forecast, or assume no extra
      // delay after departure, and say so.
      if (depth === 0) {
        trip.unknown.push(leg.train);
        return trip;
      }
      trip.assumedArrivals.add(leg.train);
      arrivalDelay = arrivalDelay ?? leg.from.delay ?? 0;
    }
    readyAt = late(leg.to.planned, arrivalDelay);
    trip.taken.push(leg);
  }

  trip.arrival = readyAt;
  return trip;
}

async function alternatives(
  station: StationRef,
  readyAt: number,
  transfer: Minutes,
  depth: number,
  walk: Walk,
): Promise<Trip[]> {
  const earliestBoarding = readyAt + transfer * MINUTE;
  // Two windows: late-running earlier trains, and the normal forward search (6 results each).
  const lookback = await walk.findAlternatives(station.id, earliestBoarding - LOOKBACK_MIN * MINUTE);
  const forward = await walk.findAlternatives(station.id, earliestBoarding);
  // The same itinerary can come back from both windows; keep the copy with the most known actuals.
  const byKey = new Map<string, Journey>();
  const unknowns = (j: Journey) => j.legs.filter((l) => l.to.delay === null || l.to.forecast).length;
  for (const c of [...lookback, ...forward]) {
    const key = c.legs.map((l) => `${l.train}@${l.from.planned}`).join("|");
    const kept = byKey.get(key);
    if (!kept || unknowns(c) < unknowns(kept)) byKey.set(key, c);
  }
  const candidates = [...byKey.values()];
  const trips: Trip[] = [];
  for (const candidate of candidates) {
    const first = candidate.legs[0];
    if (!first || !catchable(first, readyAt, transfer)) continue;
    const trip = await travel(candidate.legs, readyAt, transfer === 0, depth + 1, walk);
    if (trip.arrival !== null) trips.push(trip);
  }
  return trips;
}

function earliest(trips: Trip[]): Trip | null {
  return trips.reduce<Trip | null>((best, t) => (!best || t.arrival! < best.arrival! ? t : best), null);
}

const verified = (t: Trip) => t.assumedArrivals.size === 0;

function asAlternative(t: Trip): Alternative {
  return { legs: t.taken, arrival: toIso(t.arrival!), assumedOnTime: [...t.assumedArrivals] };
}

// Fastest-catchable-alternative rule for trains that ran late but could still be boarded: from every
// boarding point, another train may have arrived sooner. Only alternatives with known actuals replace
// the arrival; a timetable-only candidate is reported, never used to deny compensation on assumptions.
async function fasterFromBoardings(
  planned: Journey,
  trip: Trip,
  baseline: number,
  walk: Walk,
): Promise<{ trip: Trip; unverified: Trip | null }> {
  let best = trip;
  let bestArrival = baseline;
  let unverified: Trip | null = null;
  for (const b of trip.boardings) {
    // The traveller's own remaining itinerary is what already happened; anything else is an alternative.
    const own = planned.legs.slice(b.index).map((l) => l.train).join("|");
    const found = (await alternatives(b.station, b.readyAt, b.transfer, 0, walk)).filter(
      (t) => t.taken.map((l) => l.train).join("|") !== own,
    );
    // Among equal arrivals, staying on the train the traveller boards here wins (earliest keeps the first).
    const boarded = planned.legs[b.index]!.train;
    found.sort((x, y) => Number(y.taken[0]?.train === boarded) - Number(x.taken[0]?.train === boarded));
    const known = earliest(found.filter(verified));
    if (known && known.arrival! < bestArrival) {
      best = {
        ...known,
        taken: [...planned.legs.slice(0, b.index), ...known.taken],
        alternative: { legs: known.taken, arrival: known.arrival!, assumedOnTime: new Set() },
        boardings: [],
      };
      bestArrival = known.arrival!;
    }
    const fastest = earliest(found);
    if (fastest && !verified(fastest) && (!unverified || fastest.arrival! < unverified.arrival!)) unverified = fastest;
  }
  if (unverified && unverified.arrival! >= bestArrival) unverified = null;
  return { trip: best, unverified };
}

function combine(computed: number | null, observed: number | null): { actual: number | null; basis: ArrivalBasis | null } {
  if (observed === null) return { actual: computed, basis: computed === null ? null : "computed" };
  if (computed === null) return { actual: observed, basis: "observed" };
  return { actual: Math.min(observed, computed), basis: "min(observed, computed)" };
}

export async function evaluate(
  planned: Journey,
  options: EvaluateOptions,
  findAlternatives: FindAlternatives,
): Promise<Evaluation> {
  const first = planned.legs[0];
  const last = planned.legs.at(-1);
  if (!first || !last) throw new Error("journey has no legs");

  const plannedArrival = fromIso(last.to.planned);
  const walk: Walk = { findAlternatives, minTransfer: options.minTransfer };
  const observed = options.observedArrival === null ? null : fromIso(options.observedArrival);
  // At the origin the traveller is on the platform for their own train, even when it leaves early
  // (the official record has trains leaving seconds early): every reroute from there starts no later.
  const start = Math.min(fromIso(first.from.planned), departureTime(first));
  let trip = await travel(planned.legs, start, true, 0, walk);
  let unverified: Trip | null = null;
  // An HH:MM observation is some instant in that minute: an alternative arriving any time in it explains
  // the observation, so the cutoff for adopting one is the minute's last ms, not HH:MM:00.
  const baseline = combine(trip.arrival, observed === null ? null : observed + MINUTE - 1).actual;
  if (baseline !== null && baseline > plannedArrival) {
    ({ trip, unverified } = await fasterFromBoardings(planned, trip, baseline, walk));
  }
  const { actual, basis } = combine(trip.arrival, observed);
  const delaySeconds = actual === null ? null : Math.round((actual - plannedArrival) / 1000);

  return {
    plannedArrival: toIso(plannedArrival),
    actualArrival: actual === null ? null : toIso(actual),
    arrivalBasis: basis,
    // Whole minutes counted down, as Infrabel does (5:59 late is on time) and as "at least 60 minutes"
    // reads conservatively. Whole-minute inputs (iRail, manual) land exactly on a minute.
    delayMinutes: delaySeconds === null ? null : Math.floor(delaySeconds / 60),
    delaySeconds,
    missedConnections: trip.missed,
    fastestAlternative: trip.alternative && {
      legs: trip.alternative.legs,
      arrival: toIso(trip.alternative.arrival),
      assumedOnTime: [...trip.alternative.assumedOnTime],
    },
    fasterIfOnTime: unverified && asAlternative(unverified),
    trainsTaken: trip.arrival === null ? [] : trip.taken.map((leg) => leg.train),
    unknownActuals: trip.unknown,
    noAlternativeFrom: trip.stranded,
  };
}
