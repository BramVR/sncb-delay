import { CliError } from "./errors.ts";
import type { Journey, Leg, Stop } from "./evaluate.ts";
import { localDate, localTime, toIso } from "./time.ts";

export const VERSION = "0.1.0";
export const USER_AGENT = `sncb-delay/${VERSION} (+https://github.com/BramVR/sncb-delay)`;
export const IRAIL_BASE = "https://api.irail.be/v1";

// `body` streams large downloads (Infrabel monthly files are ~340 MB); `text()` reads small ones.
export type FetchLike = (
  url: string,
  init: { headers: Record<string, string> },
) => Promise<{ status: number; text(): Promise<string>; body?: ReadableStream<Uint8Array> | null }>;

export type Connections = { url: string; journeys: Journey[]; realtime: boolean };

type RawStationInfo = { id: string; standardname?: string; name?: string };
type RawVehicle = { shortname: string };
type RawEnd = {
  station: string;
  stationinfo: RawStationInfo;
  time: string;
  delay: string;
  canceled: string;
  vehicle: string;
  vehicleinfo: RawVehicle;
};
type RawVia = { arrival: RawEnd; departure: RawEnd };
type RawConnection = { departure: RawEnd; arrival: RawEnd; vias?: { via: RawVia[] } };

export function connectionsUrl(from: string, to: string, atMs: number): string {
  const [y, m, d] = localDate(atMs).split("-") as [string, string, string];
  const params = new URLSearchParams({
    from,
    to,
    date: `${d}${m}${y.slice(2)}`,
    time: localTime(atMs).replace(":", ""),
    timesel: "departure",
    results: "6",
    format: "json",
    lang: "nl",
  });
  return `${IRAIL_BASE}/connections/?${params}`;
}

function ends(c: RawConnection): RawEnd[] {
  const vias = c.vias?.via ?? [];
  return [c.departure, ...vias.flatMap((v) => [v.arrival, v.departure]), c.arrival];
}

// iRail reports delay "0" both for on-time trains and for trains it has no realtime data on.
// A response only carries realtime if some stop in it is non-zero or canceled; then its zeros are trusted.
export function carriesRealtime(connections: RawConnection[]): boolean {
  return connections.some((c) => ends(c).some((e) => e.delay !== "0" || e.canceled === "1"));
}

// A delay on a stop that has not happened yet is a forecast, not an actual.
function stop(end: RawEnd, realtime: boolean, nowMs: number): Stop {
  const plannedMs = Number(end.time) * 1000;
  const delaySec = Number(end.delay);
  const forecast = realtime && plannedMs + delaySec * 1000 > nowMs;
  return {
    station: { id: end.stationinfo.id, name: end.station },
    planned: toIso(plannedMs),
    delay: realtime ? Math.round(delaySec / 60) : null,
    ...(forecast ? { forecast } : {}),
    canceled: realtime && end.canceled === "1",
  };
}

function toJourney(c: RawConnection, realtime: boolean, nowMs: number): Journey {
  const vias = c.vias?.via ?? [];
  const boardings = [c.departure, ...vias.map((v) => v.departure)];
  const alightings = [...vias.map((v) => v.arrival), c.arrival];
  const legs: Leg[] = boardings.map((board, i) => ({
    train: board.vehicleinfo.shortname,
    vehicleId: board.vehicle,
    from: stop(board, realtime, nowMs),
    to: stop(alightings[i]!, realtime, nowMs),
  }));
  return { legs };
}

function isConnectionList(body: unknown): body is { connection: RawConnection[] } {
  return typeof body === "object" && body !== null && Array.isArray((body as { connection?: unknown }).connection);
}

export function parseConnections(url: string, body: unknown, useRealtime: boolean, nowMs: number): Connections {
  if (!isConnectionList(body)) {
    const message = (body as { message?: unknown } | null)?.message;
    throw new CliError("irail_error", `iRail returned no connections: ${typeof message === "string" ? message : "unexpected body"}`, 1, { url });
  }
  const realtime = useRealtime && carriesRealtime(body.connection);
  return { url, realtime, journeys: body.connection.map((c) => toJourney(c, realtime, nowMs)) };
}

export type IrailClient = {
  // `realtime` defaults to the client's useRealtime; false asks for the timetable only.
  connections(from: string, to: string, atMs: number, realtime?: boolean): Promise<Connections>;
};

export function createIrailClient(opts: {
  fetch: FetchLike;
  useRealtime?: boolean;
  minIntervalMs?: number;
  sleep?: (ms: number) => Promise<void>;
  now?: () => number;
}): IrailClient {
  const minInterval = opts.minIntervalMs ?? 350;
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  let last = -Infinity;

  async function get(url: string): Promise<unknown> {
    for (let attempt = 0; ; attempt++) {
      const wait = last + minInterval - Date.now();
      if (wait > 0) await sleep(wait);
      last = Date.now();
      let res: Awaited<ReturnType<FetchLike>>;
      let text: string;
      try {
        res = await opts.fetch(url, { headers: { "User-Agent": USER_AGENT, Accept: "application/json" } });
        text = await res.text();
      } catch (err) {
        throw new CliError("irail_error", `iRail request failed: ${(err as Error).message}`, 1, { url });
      }
      const retryable = res.status === 429 || res.status >= 500;
      let body: unknown;
      try {
        body = JSON.parse(text);
      } catch {
        body = undefined;
      }
      if (body !== undefined && !retryable) return body;
      if (attempt >= 1) {
        throw new CliError("irail_error", `iRail request failed (HTTP ${res.status}): ${text.slice(0, 200)}`, 1, { url });
      }
      await sleep(1000);
    }
  }

  return {
    async connections(from, to, atMs, realtime = opts.useRealtime ?? true) {
      const url = connectionsUrl(from, to, atMs);
      return parseConnections(url, await get(url), realtime, (opts.now ?? Date.now)());
    },
  };
}
