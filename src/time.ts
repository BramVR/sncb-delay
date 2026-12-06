const ZONE = "Europe/Brussels";
const MINUTE = 60_000;

const partsFormatter = new Intl.DateTimeFormat("en-GB", {
  timeZone: ZONE,
  hourCycle: "h23",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
});

type LocalParts = { year: string; month: string; day: string; hour: string; minute: string; second: string };

function localParts(epochMs: number): LocalParts {
  const out: Record<string, string> = {};
  for (const part of partsFormatter.formatToParts(epochMs)) out[part.type] = part.value;
  return out as LocalParts;
}

function offsetMinutes(epochMs: number): number {
  const p = localParts(epochMs);
  const asUtc = Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour, +p.minute, +p.second);
  return Math.round((asUtc - Math.floor(epochMs / 1000) * 1000) / MINUTE);
}

export function brusselsToEpoch(date: string, time: string): number {
  const [y, mo, d] = date.split("-").map(Number) as [number, number, number];
  const [h, mi] = time.split(":").map(Number) as [number, number];
  const wall = Date.UTC(y, mo - 1, d, h, mi);
  const first = wall - offsetMinutes(wall) * MINUTE;
  return wall - offsetMinutes(first) * MINUTE;
}

// Every instant the wall clock reads `time` on `date`, ascending: none in the spring gap, two in the
// hour repeated on the autumn change. Offsets move by one hour, so the instants lie within an hour of
// brusselsToEpoch's.
export function brusselsInstants(date: string, time: string): number[] {
  const near = brusselsToEpoch(date, time);
  return [near - 3600_000, near, near + 3600_000].filter((ms) => localDate(ms) === date && localTime(ms) === time);
}

// Ingest converts millions of Infrabel timestamps: cache each local hour's start, since Belgian
// offsets only change on the hour. Accepts "H:MM:SS" or "HH:MM:SS" (Infrabel drops leading zeros).
// The wall hour repeated on the autumn change (02:00-02:59) maps to its first instance; ingest
// moves a planned time to the second one when the train's order requires it, and the store reads
// actual times in that hour as missing (see repeatedHour).
const hourStart = new Map<string, number>();

export function brusselsToEpochSeconds(date: string, time: string): number {
  const [h, mi, s] = time.split(":") as [string, string, string | undefined];
  const key = `${date}T${h}`;
  let start = hourStart.get(key);
  if (start === undefined) {
    start = brusselsToEpoch(date, `${h}:00`) / 1000;
    if (repeatedHour(start - 3600)) start -= 3600;
    hourStart.set(key, start);
  }
  return start + Number(mi) * 60 + Number(s ?? 0);
}

// True when the wall clock shows the same time again one hour later: the first instance of the
// hour repeated on the autumn change. Offsets change on the UTC hour, so cache per UTC hour.
const repeated = new Map<number, boolean>();

export function repeatedHour(epochSeconds: number): boolean {
  const hour = Math.floor(epochSeconds / 3600);
  let hit = repeated.get(hour);
  if (hit === undefined) {
    hit = offsetMinutes(hour * 3600_000) - offsetMinutes((hour + 1) * 3600_000) === 60;
    repeated.set(hour, hit);
  }
  return hit;
}

// Either instance of that repeated hour: a wall time in it names two instants, so an actual time
// there cannot be placed (see placeable in store.ts), and a legacy check through it is rerun (certaintyOfSaved).
export const inRepeatedHour = (epochSeconds: number) => repeatedHour(epochSeconds) || repeatedHour(epochSeconds - 3600);

export function toIso(epochMs: number): string {
  const p = localParts(epochMs);
  const off = offsetMinutes(epochMs);
  const sign = off < 0 ? "-" : "+";
  const abs = Math.abs(off);
  const hh = String(Math.floor(abs / 60)).padStart(2, "0");
  const mm = String(abs % 60).padStart(2, "0");
  return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}:${p.second}${sign}${hh}:${mm}`;
}

export function fromIso(iso: string): number {
  return Date.parse(iso);
}

export function localDate(epochMs: number): string {
  const p = localParts(epochMs);
  return `${p.year}-${p.month}-${p.day}`;
}

export function localTime(epochMs: number): string {
  const p = localParts(epochMs);
  return `${p.hour}:${p.minute}`;
}

export function addMonths(date: string, months: number): string {
  const [y, m, d] = date.split("-").map(Number) as [number, number, number];
  const target = new Date(Date.UTC(y, m - 1 + months, 1));
  const lastDay = new Date(Date.UTC(target.getUTCFullYear(), target.getUTCMonth() + 1, 0)).getUTCDate();
  target.setUTCDate(Math.min(d, lastDay));
  return target.toISOString().slice(0, 10);
}

export function isCalendarDate(date: string): boolean {
  const [y, m, d] = date.split("-").map(Number) as [number, number, number];
  return new Date(Date.UTC(y, m - 1, d)).toISOString().slice(0, 10) === date;
}

export function addDays(date: string, days: number): string {
  const [y, m, d] = date.split("-").map(Number) as [number, number, number];
  return new Date(Date.UTC(y, m - 1, d + days)).toISOString().slice(0, 10);
}

export { MINUTE };
