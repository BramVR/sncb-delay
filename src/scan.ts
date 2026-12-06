import { type CheckContext, type CheckOutput, checkTrip, claimForm, DERIVED_PLAN_STEP, IRAIL_ATTRIBUTION, ingestAdvice } from "./check.ts";
import { CliError } from "./errors.ts";
import { INFRABEL_ATTRIBUTION } from "./infrabel.ts";
import { COMPENSATION_URL_NL, DELAY_CERTIFICATE_URL, type TicketType, trackRule } from "./rules.ts";
import { addDays, addMonths, localDate } from "./time.ts";

export const WEEKDAYS = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"] as const;
export type Weekday = (typeof WEEKDAYS)[number];

export type ScanQuery = {
  from: string;
  to: string;
  dep: string;
  since: string;
  until: string;
  weekdays: Weekday[];
  ticket: TicketType;
  price?: number;
  minTransfer: number;
};

type Base = { date: string; weekday: Weekday };
type Measured = Base & {
  delayMinutes: number;
  delaySeconds: number;
  plannedArrival: string;
  actualArrival: string;
  trainsTaken: string[];
  basis: CheckOutput["planned"]["basis"];
};
export type ScanDay =
  | (Measured & { status: "delayed"; reached60: boolean })
  | (Measured & { status: "ok" })
  | (Base & { status: "unknown"; reason: string; nextStep: string })
  | (Base & { status: "no-departure"; reason: string });

const QUALIFYING_MINUTES = trackRule("frequent-delays").thresholdMinutes;
const LONG_DELAY_MINUTES = trackRule("occasional-long-delay").thresholdMinutes;
const FREQUENT_COUNT = 10;
const FREQUENT_WINDOW_MONTHS = 6;
const hhmm = (iso: string) => iso.slice(11, 16);
const weekdayOf = (date: string) => WEEKDAYS[new Date(`${date}T12:00:00Z`).getUTCDay()]!;

// Infrabel data shows when the train ran late, never who was on it.
export const TRAVEL_CAVEAT =
  "These are dates this train ran late, not trips you took: a late train in the data is not proof you rode it. A claim needs that you made that trip with a valid ticket, so confirm each date before claiming.";

const CERTIFICATE_STEP = `Get the delay certificate (${DELAY_CERTIFICATE_URL}, about 7 days back) and run check with manual actuals.`;

// 0: under 30 minutes, 1: 30-59, 2: 60 or more.
const band = (minutes: number) => (minutes >= LONG_DELAY_MINUTES ? 2 : minutes >= QUALIFYING_MINUTES ? 1 : 0);

// Trains the day's verdict rests on without an actual: the reroute's assumed arrivals, and those of a
// faster unverified route when it would land in another delay band.
function assumedOnTime(check: CheckOutput): string[] {
  if (check.delayMinutes === null) return [];
  const trains = [...(check.fastestAlternative?.assumedOnTime ?? [])];
  const faster = check.fasterIfOnTime;
  if (faster) {
    const minutes = Math.floor((Date.parse(faster.arrival) - Date.parse(check.planned.arrival)) / 60_000);
    if (band(minutes) !== band(check.delayMinutes)) trains.push(...faster.assumedOnTime);
  }
  return [...new Set(trains)];
}

function classify(date: string, check: CheckOutput, nowMs: number): ScanDay {
  const base = { date, weekday: weekdayOf(date) };
  // Without the timetable the itinerary itself is a guess (see check's note): no delay on it is proof.
  if (check.planned.basis === "infrabel-planned") {
    return {
      ...base,
      status: "unknown",
      reason: `iRail timetable unavailable for this departure: the itinerary was derived from Infrabel data, which cannot show a canceled train or tell which train the traveller was planned on${check.delayMinutes === null ? "" : ` (measured ${check.delayMinutes} min against it, not proof)`}`,
      nextStep: DERIVED_PLAN_STEP,
    };
  }
  // A computed arrival that assumed a train on time is a timetable estimate, not a measured result.
  const assumed = assumedOnTime(check);
  if (check.actualArrival !== null && assumed.length) {
    return {
      ...base,
      status: "unknown",
      reason: `the computed arrival (${hhmm(check.actualArrival)}) assumes ${assumed.join(", ")} ran on time: no actual time for them on ${date}`,
      nextStep: `${CERTIFICATE_STEP} Or rerun check with --delay "TRAIN=MIN" for ${assumed.join(", ")}.`,
    };
  }
  if (check.actualArrival === null || check.delayMinutes === null || check.delaySeconds === null) {
    const official = check.actuals.sources.some((s) => s.kind === "infrabel");
    const reason = official
      ? `Infrabel data for ${date} does not settle the arrival: ${check.notes.filter((n) => !n.startsWith("Next steps")).join(" ")}`
      : `no official actuals stored for ${date}${check.notes.some((n) => n.includes("not finished")) ? " and the journey has not finished" : "; iRail realtime is gone after about 2 days"}`;
    return { ...base, status: "unknown", reason, nextStep: (official ? null : ingestAdvice(date, nowMs)) ?? CERTIFICATE_STEP };
  }
  const measured = {
    ...base,
    delayMinutes: check.delayMinutes,
    delaySeconds: check.delaySeconds,
    plannedArrival: hhmm(check.planned.arrival),
    actualArrival: hhmm(check.actualArrival),
    trainsTaken: check.trainsTaken,
    basis: check.planned.basis,
  };
  return check.delayMinutes >= QUALIFYING_MINUTES
    ? { ...measured, status: "delayed", reached60: check.delayMinutes >= LONG_DELAY_MINUTES }
    : { ...measured, status: "ok" };
}

// Most qualifying dates inside any 6-month window that starts on one of them.
function bestWindow(dates: string[]): { count: number; first: string | null } {
  const sorted = [...dates].sort();
  let best = { count: 0, first: null as string | null };
  for (const start of sorted) {
    const end = addMonths(start, FREQUENT_WINDOW_MONTHS);
    const count = sorted.filter((d) => d >= start && d < end).length;
    if (count > best.count) best = { count, first: start };
  }
  return best;
}

export async function scan(q: ScanQuery, ctx: CheckContext) {
  const days: ScanDay[] = [];
  const claims: unknown[] = [];
  const today = localDate(ctx.now());
  for (let date = q.since; date <= q.until; date = addDays(date, 1)) {
    if (!q.weekdays.includes(weekdayOf(date))) continue;
    let check: CheckOutput;
    try {
      check = await checkTrip({ ...q, date, offline: false, manual: null }, ctx);
    } catch (err) {
      if (!(err instanceof CliError)) throw err;
      const base = { date, weekday: weekdayOf(date) };
      if (err.code === "no_matching_departure") days.push({ ...base, status: "no-departure", reason: err.message });
      else {
        const steps = err.details?.nextSteps;
        const nextStep = Array.isArray(steps) ? steps.join(" ") : (ingestAdvice(date, ctx.now()) ?? CERTIFICATE_STEP);
        days.push({ ...base, status: "unknown", reason: err.message, nextStep });
      }
      continue;
    }
    const day = classify(date, check, ctx.now());
    days.push(day);
    if (day.status === "delayed" && day.reached60) {
      const form = claimForm(check);
      claims.push({
        date,
        deadlinePassed: form.claimDeadline !== null && form.claimDeadline < today,
        actualArrival: check.actualArrival,
        delaySeconds: check.delaySeconds,
        form,
        evidence: check.actuals.evidence,
        notes: check.notes,
      });
    }
  }

  const qualifying = days.filter((d) => d.status === "delayed").map((d) => d.date);
  const unknown = days.filter((d) => d.status === "unknown").map((d) => d.date);
  const known = bestWindow(qualifying);
  const possible = bestWindow([...qualifying, ...unknown]);
  const reached = known.count >= FREQUENT_COUNT ? true : possible.count >= FREQUENT_COUNT ? null : false;
  const rule = trackRule("frequent-delays");
  const count = (status: ScanDay["status"]) => days.filter((d) => d.status === status).length;

  return {
    schema: "sncb-delay/scan@1",
    query: q,
    caveat: TRAVEL_CAVEAT,
    summary: {
      dates: days.length,
      delayed: count("delayed"),
      delayed60: claims.length,
      ok: count("ok"),
      unknown: count("unknown"),
      noDeparture: count("no-departure"),
    },
    claims,
    frequentDelays: {
      appliesToTicket: q.ticket === "season",
      thresholdMinutes: rule.thresholdMinutes,
      requiredDelays: FREQUENT_COUNT,
      windowMonths: FREQUENT_WINDOW_MONTHS,
      count: qualifying.length,
      dates: qualifying,
      bestWindow: known,
      // null: unknown days could still complete 10 within 6 months.
      reached,
      ...(reached && known.first
        ? { filingWindow: { opens: addMonths(known.first, 6), closes: addMonths(known.first, 9), basis: "from the first qualifying delay in the window" } }
        : {}),
      conditions: rule.conditions,
      source: COMPENSATION_URL_NL,
      note: "Counts only this departure; other delayed trips on the same route count too.",
    },
    days,
    attribution: [IRAIL_ATTRIBUTION, INFRABEL_ATTRIBUTION],
  };
}
