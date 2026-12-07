// Infrabel day data as journeys: overlay official actuals on a planned itinerary, derive a planned
// itinerary when iRail cannot, and find alternatives from the trains that actually ran.
import type { Journey, Leg, StationRef, Stop } from "./evaluate.ts";
import { type DayData, domesticTicketValid, LICENSE, type Stations, type StopRecord, trainLabel, trainNumber } from "./infrabel.ts";
import { localDate, localTime, toIso } from "./time.ts";

type Mode = "planned" | "actual";
type Departure = { time: number; run: number; stop: number };
type Ride = { run: number; board: number; alight: number };
type Label = { time: number; rides: Ride[] };

const MAX_TRANSFERS = 2;
const HORIZON_S = 6 * 3600;
const ALTERNATIVE_WINDOW_S = 3 * 3600;
const MAX_ALTERNATIVES = 20;

// overriddenBy: a manual value replaced this official time in the computation.
export type OfficialRecord = { station: string; ptcar: number; planned: string; actual: string; delaySeconds: number; overriddenBy?: "manual" };
export type Evidence = { train: string; boarding: OfficialRecord | null; alighting: OfficialRecord | null };
export type InfrabelSource = { kind: "infrabel"; dataset: string; date: string; url: string; license: typeof LICENSE };

const iso = (seconds: number) => toIso(seconds * 1000);
// Exact official delay as fractional minutes: evaluate then lands on the official second.
const minutes = (seconds: number) => seconds / 60;

// An overlaid stop carries only the official outcome: never an iRail forecast flag.
const official = (s: Stop, delay: number | null, canceled: boolean): Stop => ({ station: s.station, planned: s.planned, delay, canceled });

// Actual mode boards and alights only on official times, never estimates. A stop with a planned time
// and no official one is skipped, and the search names it so check can say the result is not definite
// (Sep-Nov 2026: one run's last stop, see missingDepartures, and the 20 actual times in the repeated
// autumn hour, which the store reads as missing).
const departs = (s: StopRecord, mode: Mode) => (s.plannedDep === null ? null : mode === "planned" ? s.plannedDep : s.actualDep);
const arrives = (s: StopRecord, mode: Mode) => (s.plannedArr === null ? null : mode === "planned" ? s.plannedArr : s.actualArr);

export type Day = ReturnType<typeof day>;

export function day(data: DayData, places: Stations) {
  const runs = data.trains;
  const byNumber = new Map(runs.map((r) => [r.number, r]));
  const indexes = new Map<Mode, Map<number, Departure[]>>();
  // Departures with a planned time and no official one, by PTCAR: actual mode cannot board them.
  // A run's last stored stop is no gap: past it the data has no stop, so no route could use the
  // departure (2026-10-12: IC 2131 ended at Namen, planned on to Brussel-Zuid).
  let gaps: Map<number, Departure[]> | undefined;
  const ptcarById = new Map<string, number | null>();
  // The itinerary's label per train number, so a train reads the same in planned legs and alternatives
  // (evaluate tells the traveller's own train apart by label, and manual --delay keys match labels).
  const labels = new Map<string, string>();

  function departures(mode: Mode): Map<number, Departure[]> {
    let index = indexes.get(mode);
    if (index) return index;
    index = new Map();
    // Searches board only trains a domestic ticket covers; overlay still finds any train by number.
    for (const [r, run] of runs.entries()) {
      if (!domesticTicketValid(run)) continue;
      for (const [i, s] of run.stops.entries()) {
        const time = departs(s, mode);
        if (time !== null) push(index, s.ptcar, { time, run: r, stop: i });
      }
    }
    for (const list of index.values()) list.sort((a, b) => a.time - b.time);
    indexes.set(mode, index);
    return index;
  }

  function missingDepartures(ptcar: number): Departure[] {
    if (!gaps) {
      gaps = new Map();
      for (const [r, run] of runs.entries()) {
        if (!domesticTicketValid(run)) continue;
        run.stops.forEach((s, i) => {
          if (s.plannedDep !== null && s.actualDep === null && i < run.stops.length - 1) push(gaps!, s.ptcar, { time: s.plannedDep, run: r, stop: i });
        });
      }
    }
    return gaps.get(ptcar) ?? [];
  }

  const unusable = (r: number, i: number, side: "arrival" | "departure") => {
    const run = runs[r]!;
    const s = run.stops[i]!;
    const planned = side === "arrival" ? s.plannedArr! : s.plannedDep!;
    return `${labels.get(run.number) ?? trainLabel(run)} at ${ref(s.ptcar).name} (planned ${side} ${iso(planned).slice(11, 19)}, no official time)`;
  };

  const ref = (ptcar: number): StationRef => ({ id: `ptcar:${ptcar}`, name: places.byPtcar.get(ptcar)?.commercialNl ?? `PTCAR ${ptcar}` });

  // iRail station ids map to PTCARs by name (remembered per id); Infrabel-built legs carry "ptcar:N".
  function ptcarOf(station: StationRef): number | null {
    if (!station.id.startsWith("ptcar:") && !ptcarById.has(station.id)) {
      const hit = places.find(station.name);
      ptcarById.set(station.id, "ptcar" in hit ? hit.ptcar : null);
    }
    return ptcarOfId(station.id);
  }

  const ptcarOfId = (id: string) => (id.startsWith("ptcar:") ? Number(id.slice(6)) : (ptcarById.get(id) ?? null));

  function stop(ptcar: number, planned: number, actual: number | null, mode: Mode): Stop {
    return { station: ref(ptcar), planned: iso(planned), delay: mode === "planned" || actual === null ? null : minutes(actual - planned), canceled: false };
  }

  function leg(ride: Ride, mode: Mode): Leg {
    const run = runs[ride.run]!;
    const b = run.stops[ride.board]!;
    const a = run.stops[ride.alight]!;
    return {
      train: labels.get(run.number) ?? trainLabel(run),
      vehicleId: `infrabel:${run.number}`,
      from: stop(b.ptcar, b.plannedDep!, b.actualDep, mode),
      to: stop(a.ptcar, a.plannedArr!, a.actualArr, mode),
    };
  }

  // Earliest arrival at `dest` riding one of `starts` first, with up to two transfers of at least
  // minTransfer minutes at the same station (round-based, like RAPTOR). In actual mode, every stop the
  // search skipped for lack of an official time goes into `skipped`: deliberately coarse (any such
  // arrival on a ridden train, any such departure from a reached station, up to the horizon), so a
  // result it might have changed is never reported as definite.
  function search(starts: { run: number; stop: number }[], dest: number, mode: Mode, minTransfer: number, horizon: number, skipped?: Set<string>): Label | null {
    const best = new Map<number, Label>();
    const bound = () => best.get(dest)?.time ?? Infinity;
    const ride = (before: Ride[], r: number, board: number, out: Map<number, Label>) => {
      const stops = runs[r]!.stops;
      // Latest official time on this ride before stop j: a missing arrival can be as early as this,
      // so it counts as skipped when this is inside the horizon, even if its planned time is past it.
      let last = departs(stops[board]!, mode) ?? -Infinity;
      for (let j = board + 1; j < stops.length; j++) {
        const time = arrives(stops[j]!, mode);
        const planned = stops[j]!.plannedArr;
        if (time === null && planned !== null && (planned <= horizon || last <= horizon)) skipped?.add(unusable(r, j, "arrival"));
        last = Math.max(last, time ?? -Infinity, departs(stops[j]!, mode) ?? -Infinity);
        if (time === null || time > horizon || time >= bound()) continue;
        const p = stops[j]!.ptcar;
        if ((best.get(p)?.time ?? Infinity) <= time) continue;
        const label = { time, rides: [...before, { run: r, board, alight: j }] };
        best.set(p, label);
        out.set(p, label);
      }
    };
    let marked = new Map<number, Label>();
    for (const s of starts) ride([], s.run, s.stop, marked);
    const index = departures(mode);
    for (let round = 1; round <= MAX_TRANSFERS && marked.size; round++) {
      const next = new Map<number, Label>();
      for (const [p, label] of marked) {
        if (p === dest) continue;
        const list = index.get(p) ?? [];
        const used = new Set(label.rides.map((x) => x.run));
        if (skipped) for (const g of missingDepartures(p)) if (g.time <= horizon && !used.has(g.run)) skipped.add(unusable(g.run, g.stop, "departure"));
        for (let i = lowerBound(list, label.time + minTransfer * 60); i < list.length; i++) {
          const d = list[i]!;
          if (d.time >= bound() || d.time > horizon) break;
          if (!used.has(d.run)) ride(label.rides, d.run, d.stop, next);
        }
      }
      marked = next;
    }
    return best.get(dest) ?? null;
  }

  return {
    data,
    places,
    ptcarOf,
    ref,

    // Planned itineraries from Infrabel planned times whose first train leaves `from` in the Brussels
    // wall-clock minute `dep` (HH:MM) on `date`, one per UTC offset: the earliest planned arrival among
    // the trains leaving in that minute (planned times carry seconds: 11:41:00 and 11:41:24 are one
    // minute). On the autumn change the minute occurs at two offsets; the caller must not pick one.
    planned(from: number, to: number, date: string, dep: string, minTransfer: number): Journey[] {
      const starts = (departures("planned").get(from) ?? []).filter((d) => localTime(d.time * 1000) === dep && localDate(d.time * 1000) === date);
      const offset = (d: Departure) => iso(d.time).slice(19);
      const out: Journey[] = [];
      for (const at of new Set(starts.map(offset))) {
        const same = starts.filter((d) => offset(d) === at);
        const label = search(same, to, "planned", minTransfer, same[0]!.time + HORIZON_S);
        if (label) out.push({ legs: label.rides.map((r) => leg(r, "planned")) });
      }
      return out;
    },

    // Departures from `from` at or after depMs that reach `to`, by planned time (for "nearest" lists).
    nearest(from: number, to: number, depMs: number, minTransfer: number, limit = 5): Journey[] {
      const list = departures("planned").get(from) ?? [];
      const out: Journey[] = [];
      for (let i = lowerBound(list, depMs / 1000); i < list.length && out.length < limit; i++) {
        const d = list[i]!;
        const label = search([d], to, "planned", minTransfer, d.time + HORIZON_S);
        if (label) out.push({ legs: label.rides.map((r) => leg(r, "planned")) });
      }
      return out;
    },

    // One candidate per distinct first train leaving the station within 3 h of `atMs` (actual time),
    // each the earliest actual arrival at `to` when boarding that train first. Ordered by arrival, then
    // earliest departure (a traveller takes the first train that gets them there), then fewest legs;
    // evaluate keeps the first catchable candidate among equal arrivals. `unusable` names the stops the
    // search skipped for lack of an official time, first trains from here included.
    alternatives(stationId: string, atMs: number, to: number, minTransfer: number): { journeys: Journey[]; unusable: string[] } {
      const skipped = new Set<string>();
      const from = ptcarOfId(stationId);
      if (from === null) return { journeys: [], unusable: [] };
      const at = atMs / 1000;
      for (const g of missingDepartures(from)) if (g.time <= at + ALTERNATIVE_WINDOW_S) skipped.add(unusable(g.run, g.stop, "departure"));
      const list = departures("actual").get(from) ?? [];
      const seen = new Set<number>();
      const found: { label: Label; departs: number }[] = [];
      for (let i = lowerBound(list, at); i < list.length && list[i]!.time <= at + ALTERNATIVE_WINDOW_S; i++) {
        const d = list[i]!;
        if (seen.has(d.run)) continue;
        seen.add(d.run);
        const label = search([d], to, "actual", minTransfer, at + HORIZON_S, skipped);
        if (label) found.push({ label, departs: d.time });
      }
      found.sort((x, y) => x.label.time - y.label.time || x.departs - y.departs || x.label.rides.length - y.label.rides.length);
      return {
        journeys: found.slice(0, MAX_ALTERNATIVES).map((f) => ({ legs: f.label.rides.map((r) => leg(r, "actual")) })),
        unusable: [...skipped],
      };
    },

    // Official actuals on a planned itinerary. A train absent from the day, or a boarding/alighting
    // stop absent from its run, did not run or did not stop there: canceled.
    overlay(journey: Journey): { journey: Journey; notes: string[] } {
      const notes: string[] = [];
      const legs = journey.legs.map((leg): Leg => {
        const from = ptcarOf(leg.from.station);
        const to = ptcarOf(leg.to.station);
        if (from === null || to === null) {
          const missing = from === null ? leg.from.station.name : leg.to.station.name;
          notes.push(`${missing} is not an Infrabel operational point by that name; actuals for ${leg.train} stay unknown.`);
          return { ...leg, from: official(leg.from, null, leg.from.canceled), to: official(leg.to, null, leg.to.canceled) };
        }
        const number = trainNumber(leg.train);
        if (number !== null) labels.set(number, leg.train);
        const run = number === null ? undefined : byNumber.get(number);
        const b = run ? run.stops.findIndex((s) => s.ptcar === from) : -1;
        const a = run && b >= 0 ? run.stops.findIndex((s, i) => i > b && s.ptcar === to) : -1;
        if (!run || b < 0 || a < 0) {
          const where = !run ? "" : b < 0 ? ` at ${leg.from.station.name}` : ` at ${leg.to.station.name}`;
          notes.push(`${leg.train} not in Infrabel data for ${data.date}${where}: did not run or did not stop; treated as canceled.`);
          return { ...leg, from: official(leg.from, null, !run || b < 0), to: official(leg.to, null, true) };
        }
        const board = run.stops[b]!;
        const alight = run.stops[a]!;
        const planDep = Date.parse(leg.from.planned) / 1000;
        const planArr = Date.parse(leg.to.planned) / 1000;
        for (const [planned, official, at] of [
          [planDep, board.plannedDep, leg.from.station.name],
          [planArr, alight.plannedArr, leg.to.station.name],
        ] as const) {
          if (official !== null && Math.abs(official - planned) >= 60) {
            notes.push(`${leg.train} at ${at}: Infrabel planned ${iso(official).slice(11, 19)}, the itinerary says ${iso(planned).slice(11, 19)}; delays are measured against the itinerary.`);
          }
        }
        // Delays against the itinerary's planned time, so planned + delay lands on the official actual time.
        return {
          ...leg,
          from: official(leg.from, board.actualDep === null ? null : minutes(board.actualDep - planDep), false),
          to: official(leg.to, alight.actualArr === null ? null : minutes(alight.actualArr - planArr), false),
        };
      });
      return { journey: { legs }, notes };
    },

    evidence(legs: Leg[]): Evidence[] {
      return legs.map((leg) => {
        const number = trainNumber(leg.train);
        const run = number === null ? undefined : byNumber.get(number);
        const from = ptcarOf(leg.from.station);
        const to = ptcarOf(leg.to.station);
        const b = run ? run.stops.findIndex((s) => s.ptcar === from) : -1;
        const a = run && b >= 0 ? run.stops.findIndex((s, i) => i > b && s.ptcar === to) : -1;
        const record = (s: StopRecord | undefined, side: "Dep" | "Arr"): OfficialRecord | null => {
          const planned = s?.[`planned${side}`];
          const actual = s?.[`actual${side}`];
          if (!s || planned == null || actual == null) return null;
          return { station: ref(s.ptcar).name, ptcar: s.ptcar, planned: iso(planned), actual: iso(actual), delaySeconds: actual - planned };
        };
        return { train: leg.train, boarding: record(run?.stops[b], "Dep"), alighting: record(run?.stops[a], "Arr") };
      });
    },

    source(): InfrabelSource {
      return { kind: "infrabel", dataset: data.dataset, date: data.date, url: data.url, license: LICENSE };
    },
  };
}

function push<K, V>(map: Map<K, V[]>, key: K, value: V) {
  const list = map.get(key);
  if (list) list.push(value);
  else map.set(key, [value]);
}

function lowerBound(list: { time: number }[], time: number): number {
  let lo = 0;
  let hi = list.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (list[mid]!.time < time) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}
