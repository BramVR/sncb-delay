// Records the TypeScript CLI's exact output (stdout + exit code) for every scenario the TS test suite
// covers, so the Go port replays the same scenarios and must print byte-identical results.
// Usage: node scripts/golden.ts   (writes internal/sncb/testdata/golden/)
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { main } from "../src/cli.ts";
import { D1_URL, monthlyUrl, POINTS_URL } from "../src/infrabel.ts";
import { connectionsUrl } from "../src/irail.ts";
import { readDay, writeDay } from "../src/store.ts";
import { brusselsToEpoch, brusselsToEpochSeconds, repeatedHour, toIso } from "../src/time.ts";
import { chunked, monthlyRows, type SynthStop } from "../test/helpers.ts";

const ROOT = fileURLToPath(new URL("../", import.meta.url));
const FIX = join(ROOT, "test/fixtures");
const OUT = join(ROOT, "internal/sncb/testdata/golden");
const NOW = "2026-12-06T09:00:00+01:00";

// A step runs the CLI (args) or dumps the store (dump). Paths in args, files and stdin use $FIX, $TMP
// and $STORE; output paths are mapped back to them. "@infrabel/x" as a body or file reads a fixture.
type Served = Record<string, { status: number; body?: string }>;
type Step = {
  name: string;
  args?: string[];
  dump?: boolean;
  now?: string;
  irail?: boolean;
  served?: Served;
  stdin?: string;
  stdinFrom?: string;
  // Edits the stdinFrom output (TS only); the edited text is stored as stdin.
  stdinEdit?: (doc: any) => unknown;
  files?: Record<string, string>;
};
type Group = { name: string; steps: Step[] };

const fixture = (ref: string) => (ref.startsWith("@") ? readFileSync(join(FIX, ref.slice(1)), "utf8") : ref);
const requests: Record<string, string> = JSON.parse(readFileSync(join(FIX, "irail/requests.json"), "utf8"));
const byUrl = new Map(Object.entries(requests).map(([name, url]) => [url, name]));
const pointsServed: Served = { [POINTS_URL]: { status: 200, body: "@infrabel/points.json" } };

const ACCEPTANCE = ["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"];
const trip = (date: string) => ["--date", date, "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"];
const check = (...a: string[]) => ["check", ...a];
const HEADER = readFileSync(join(FIX, "infrabel/monthly-202610.csv"), "utf8").split("\n")[0]!;
const D1_HEADER = readFileSync(join(FIX, "infrabel/d1.csv"), "utf8").split("\n")[0]!;
const csv = (rows: string[], header = HEADER) => `${[header, ...rows].join("\n")}\n`;
const ingestMonth = (name: string, month: string, file: string, extra: Partial<Step> = {}): Step => ({
  name,
  args: ["ingest", "--month", month, "--file", file, "--store", "$STORE"],
  served: pointsServed,
  ...extra,
});

const certificate = JSON.stringify({
  source: "delay certificate",
  trains: { S322567: { arrivalDelay: 0 }, "IC 4238": { departureDelay: 0, arrivalDelay: 35 } },
});

const train4238 = (date: string, number = "4238") => [
  `${date},1,${number},IC 30,SNCB/NMBS,=,=,139,ANTWERPEN-BERCHEM,27,${date},17:51:13,${date},17:52:09,${date},17:51:00,17:52:00,${date},13,9,IC 30: X -> Y,27`,
  `${date},1,${number},IC 30,SNCB/NMBS,P,D,863,MORTSEL,27,${date},17:54:31,${date},17:54:31,${date},17:55:00,17:55:00,${date},-29,-29,IC 30: X -> Y,27`,
  `${date},1,${number},IC 30,SNCB/NMBS,,,1161,TURNHOUT,,${date},18:38:29,,,${date},18:38:00,,,29,,IC 30: X -> Y,29`,
];

const night: SynthStop[] = [
  { ptcar: 977, name: "PUURS", planned: [null, "0:49:00"], real: [null, "2:01:14"] },
  { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: ["1:46:00", "1:47:00"], real: ["2:54:17", "2:55:43"] },
  { ptcar: 863, name: "MORTSEL", planned: ["1:53:10", "1:54:00"], real: ["2:02:17", "2:03:03"] },
  { ptcar: 37, name: "ANTWERPEN-CENTRAAL", planned: ["2:02:00", null], real: ["2:09:26", null] },
];
// A train entirely outside 02:00-02:59 that night keeps every time.
const earlyNight: SynthStop[] = [
  { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, "1:30:00"], real: [null, "1:31:10"] },
  { ptcar: 732, name: "LIER", planned: ["1:58:00", null], real: ["1:59:50", null] },
];
const lateNight: SynthStop[] = [
  { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, "2:30:00"], real: [null, "2:31:00"] },
  { ptcar: 732, name: "LIER", planned: ["3:00:00", null], real: ["3:01:00", null] },
];
const pad = (t: string | null) => (t ? t.padStart(8, "0") : "");
const d1Rows = (train: string, relation: string, stops: SynthStop[]) =>
  stops.map(({ name, planned: [pa, pd], real: [ra, rd] }) => {
    const d = (t: string | null) => (t ? "2026-10-25" : "");
    return ["2026-10-25", train, relation, "SNCB/NMBS", "", pad(ra), pad(rd), pad(pa), pad(pd), "", "", `${relation}: X -> Y`, name, "", d(pa), d(pd), d(ra), d(rd)].join(",");
  });

const validityLeg = (dep: [string, string], arr: [string, string]): SynthStop[] => [
  { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, dep[0]], real: [null, dep[1]] },
  { ptcar: 732, name: "LIER", planned: [arr[0], null], real: [arr[1], null] },
];

// Synthetic iRail realtime for 2026-12-05: IC 9101 reaches Lier 20 min late, L 9104's response has no realtime.
const BERCHEM = "BE.NMBS.008821121";
const LIER = "BE.NMBS.008821311";
const TURNHOUT = "BE.NMBS.008821907";
const at = (hhmm: string) => Date.parse(`2026-12-05T${hhmm}:00+01:00`);
const end = (station: string, id: string, hhmm: string, delayMin: number, train: string) => ({
  station,
  stationinfo: { id, name: station },
  time: String(at(hhmm) / 1000),
  delay: String(delayMin * 60),
  canceled: "0",
  vehicle: `BE.NMBS.${train.replace(" ", "")}`,
  vehicleinfo: { shortname: train },
});
const plannedConn = {
  departure: end("Antwerpen-Berchem", BERCHEM, "10:00", 0, "IC 9101"),
  arrival: end("Turnhout", TURNHOUT, "10:50", 0, "L 9102"),
  vias: { via: [{ arrival: end("Lier", LIER, "10:15", 20, "IC 9101"), departure: end("Lier", LIER, "10:20", 0, "L 9102") }] },
};
const reroute = { departure: end("Lier", LIER, "10:50", 0, "L 9104"), arrival: end("Turnhout", TURNHOUT, "11:20", 0, "L 9104") };
const conns = (...connection: unknown[]) => ({ status: 200, body: JSON.stringify({ connection }) });
const assumptionServed: Served = {
  [connectionsUrl("Antwerpen-Berchem", "Turnhout", at("10:00"))]: conns(plannedConn),
  [connectionsUrl(BERCHEM, TURNHOUT, at("09:30"))]: conns(),
  [connectionsUrl(BERCHEM, TURNHOUT, at("10:00"))]: conns(),
  [connectionsUrl(LIER, TURNHOUT, at("10:07"))]: conns(reroute),
  [connectionsUrl(LIER, TURNHOUT, at("10:37"))]: conns(reroute),
};


// Synthetic iRail timetable connections (no realtime: every delay 0).
const ttEnd = (station: string, id: string, iso: string, train: string) => ({
  station,
  stationinfo: { id, name: station },
  time: String(Date.parse(iso) / 1000),
  delay: "0",
  canceled: "0",
  vehicle: `BE.NMBS.${train.replace(" ", "")}`,
  vehicleinfo: { shortname: train },
});
const ttConn = (train: string, from: [string, string, string], to: [string, string, string]) => ({ departure: ttEnd(...from, train), arrival: ttEnd(...to, train) });
const servedConns = (url: string, ...connection: unknown[]): Served => ({ [url]: { status: 200, body: JSON.stringify({ connection }) } });
const BERCHEM_ID = "BE.NMBS.008821121";
const LIER_ID = "BE.NMBS.008821311";
const LATE_25 = ["--delay", "S32 2567=25", "--delay", "IC 4239=0"];

// 2026-09-16 Veurne -> Antwerpen-Berchem 13:01 (fixture rows): IC 3035 leaves Veurne 5 s early.
const veurneTimetable = servedConns(
  connectionsUrl("Veurne", "Antwerpen-Berchem", Date.parse("2026-09-16T13:01:00+02:00")),
  ttConn("IC 3035", ["Veurne", "BE.NMBS.008892338", "2026-09-16T13:01:00+02:00"], ["Antwerpen-Berchem", BERCHEM_ID, "2026-09-16T15:07:00+02:00"]),
);
const veurne = ["--date", "2026-09-16", "--from", "Veurne", "--to", "Antwerpen-Berchem", "--dep", "13:01"];

// Derived itineraries: 2026-12-02 has IC 9201 (planned 10:15, arrives 11:20) and L 9203 (planned 10:40, arrives 11:25), both 10:00.
const berchemLierRun = (date: string, train: string, relation: string, planned: string, arrival: string) =>
  monthlyRows(date, train, relation, "SNCB/NMBS", [
    { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, "10:00:00"], real: [null, "10:00:00"] },
    { ptcar: 732, name: "LIER", planned: [planned, null], real: [arrival, null] },
  ]);
const derivedTimetable = servedConns(
  connectionsUrl("Antwerpen-Berchem", "Lier", Date.parse("2026-12-02T10:00:00+01:00")),
  ttConn("L 9203", ["Antwerpen-Berchem", BERCHEM_ID, "2026-12-02T10:00:00+01:00"], ["Lier", LIER_ID, "2026-12-02T10:40:00+01:00"]),
);
const berchemLierDep = (date: string) => check("--date", date, "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00");

// Wall-clock minute plans: L 9301 20:22:54 on 2026-10-20; on 2026-10-25 S 9401 (02:03+02:00) and S 9403 (02:03+01:00).
type T = string | null;
const stopAt = (ptcar: number, name: string, arr: T, dep: T): SynthStop => ({ ptcar, name, planned: [arr, dep], real: [arr, dep] });
const wallMinuteRows = [
  ...monthlyRows("20OCT2026", "9301", "L 23", "SNCB/NMBS", [stopAt(139, "ANTWERPEN-BERCHEM", null, "20:22:54"), stopAt(732, "LIER", "20:40:10", null)]),
  ...monthlyRows("25OCT2026", "9401", "S 1", "SNCB/NMBS", [stopAt(139, "ANTWERPEN-BERCHEM", null, "02:03:00"), stopAt(732, "LIER", "02:15:00", null)]),
  ...monthlyRows("25OCT2026", "9403", "S 1", "SNCB/NMBS", [stopAt(977, "PUURS", null, "02:50:00"), stopAt(139, "ANTWERPEN-BERCHEM", "02:03:00", "02:03:00"), stopAt(732, "LIER", "02:12:00", null)]),
];

// iRail departures at both instants of 02:03 on 2026-10-25.
const NOORD = ["Brussel-Noord", "BE.NMBS.008812005"] as const;
const CENTRAAL = ["Brussel-Centraal", "BE.NMBS.008813003"] as const;
const noordTrip = (dep: string, arr: string, train: string) => ttConn(train, [...NOORD, dep], [...CENTRAAL, arr]);
const s1996 = noordTrip("2026-10-25T02:03:00+02:00", "2026-10-25T02:07:00+02:00", "S1 1996");
const s1998 = noordTrip("2026-10-25T02:03:00+01:00", "2026-10-25T02:07:00+01:00", "S1 1998");
const s1990 = noordTrip("2026-10-25T02:03:00+02:00", "2026-10-25T02:09:00+02:00", "S1 1990");
const s1990early = noordTrip("2026-10-25T02:03:30+02:00", "2026-10-25T02:06:00+02:00", "S1 1990");
const noordUrl = connectionsUrl("Brussel-Noord", "Brussel-Centraal", Date.parse("2026-10-25T02:03:00+01:00"));
const noordRoute = ["--from", "Brussel-Noord", "--to", "Brussel-Centraal", "--dep", "02:03"];

// Stops with a planned time and no official one (2026-12-01..05), timetable train IC 9001 10:00 -> 10:15.
type P = { ptcar: number; name: string };
const BER: P = { ptcar: 139, name: "ANTWERPEN-BERCHEM" };
const BOE: P = { ptcar: 177, name: "BOECHOUT" };
const LIE: P = { ptcar: 732, name: "LIER" };
const gap = (p: P, planned: [T, T], real: [T, T]): SynthStop => ({ ...p, planned, real });
const ic9001 = (date: string) => monthlyRows(date, "9001", "IC 30", "SNCB/NMBS", [gap(BER, [null, "10:00:00"], [null, "10:00:00"]), gap(LIE, ["10:15:00", null], ["11:20:00", null])]);
const gapRows = [
  ...ic9001("01DEC2026"),
  ...monthlyRows("01DEC2026", "9002", "IC 30", "SNCB/NMBS", [gap(BER, [null, "10:05:00"], [null, "10:05:00"]), gap(BOE, ["10:10:00", "10:11:00"], [null, "10:11:00"]), gap(LIE, ["10:20:00", null], ["10:50:00", null])]),
  ...monthlyRows("01DEC2026", "9004", "L 23", "SNCB/NMBS", [gap(BOE, [null, "10:15:00"], [null, "10:15:00"]), gap(LIE, ["10:25:00", null], ["10:25:00", null])]),
  ...ic9001("02DEC2026"),
  ...monthlyRows("02DEC2026", "9006", "IC 30", "SNCB/NMBS", [gap(BER, [null, "10:05:00"], [null, "10:30:00"]), gap(BOE, ["10:18:00", "10:19:00"], [null, "10:41:00"])]),
  ...monthlyRows("02DEC2026", "9008", "L 23", "SNCB/NMBS", [gap(BOE, [null, "10:43:00"], [null, "10:43:00"]), gap(LIE, ["10:50:00", null], ["10:50:00", null])]),
  ...ic9001("03DEC2026"),
  ...monthlyRows("03DEC2026", "9002", "L 23", "SNCB/NMBS", [gap(BER, [null, "10:05:00"], [null, "10:05:00"]), gap(LIE, ["10:30:00", null], [null, null])]),
  ...ic9001("04DEC2026"),
  ...monthlyRows("04DEC2026", "9002", "L 23", "SNCB/NMBS", [gap(BER, [null, "10:05:00"], [null, null]), gap(LIE, ["10:30:00", null], ["10:30:00", null])]),
  ...ic9001("05DEC2026"),
  ...monthlyRows("05DEC2026", "9010", "L 23", "SNCB/NMBS", [gap(BER, [null, "10:05:00"], [null, "10:05:00"]), gap(BOE, ["10:10:00", "10:11:00"], ["10:10:00", "10:11:00"]), gap(LIE, ["10:30:00", null], ["10:30:00", null])]),
  ...monthlyRows("05DEC2026", "9012", "L 23", "SNCB/NMBS", [gap({ ptcar: 336, name: "DUFFEL" }, [null, "10:00:00"], [null, "10:00:00"]), gap(BOE, ["10:12:00", "10:13:00"], ["10:12:00", null])]),
];
const gapDates = ["2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"];
const gapServed: Served = Object.assign(
  {},
  ...gapDates.map((date) =>
    servedConns(
      connectionsUrl("Antwerpen-Berchem", "Lier", Date.parse(`${date}T10:00:00+01:00`)),
      ttConn("IC 9001", ["Antwerpen-Berchem", BERCHEM_ID, `${date}T10:00:00+01:00`], ["Lier", LIER_ID, `${date}T10:15:00+01:00`]),
    ),
  ),
);

// Real 2026-09-16 rows with S32 2364's Antwerpen-Zuid departure blanked.
const sepLines = readFileSync(join(FIX, "infrabel/monthly-202609.csv"), "utf8").split("\n");
const blankedSep = `${[
  sepLines[0],
  ...sepLines
    .filter((l) => l.startsWith("16SEP2026,"))
    .map((l) => {
      const f = l.split(",");
      if (f[2] === "2364" && f[7] === "64") f[12] = f[13] = f[19] = "";
      return f.join(",");
    }),
].join("\n")}\n`;

const oldDay = (dataset: string) =>
  "@gzip:" + JSON.stringify({ schema: "sncb-delay/day@1", date: "2026-12-05", dataset, url: "u", license: "CC0 1.0", ingestedAt: "t", trains: [] });
const d1Served: Served = { ...pointsServed, [D1_URL]: { status: 200, body: "@infrabel/d1.csv" } };
const replaceGroup = (name: string, file: string): Group => ({
  name,
  steps: [
    { name: "check-refused", args: check("--date", "2026-12-05", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"), files: { "store/days/2026-12-05.json.gz": file } },
    { name: "ingest-yesterday", args: ["ingest", "--yesterday", "--store", "$STORE"], served: d1Served },
    { name: "store", dump: true },
  ],
});
const savedMain = fixture("@check-main-349f23c.json");

// Real 2026-09-09: IC 2810 (11:41:00, Brussel-Noord 12:22) and IC 2309 (11:41:24, 12:32) leave Gent-Sint-Pieters in one minute.
const gent = check("--date", "2026-09-09", "--from", "Gent-Sint-Pieters", "--to", "Brussel-Noord", "--dep", "11:41");
const gentUrl = connectionsUrl("Gent-Sint-Pieters", "Brussel-Noord", Date.parse("2026-09-09T11:41:00+02:00"));
const gentRun = (train: string, arrives: string) =>
  ttConn(train, ["Gent-Sint-Pieters", "test:Gent-Sint-Pieters", "2026-09-09T11:41:00+02:00"], ["Brussel-Noord", "test:Brussel-Noord", arrives]);
const ic2810 = gentRun("IC 2810", "2026-09-09T12:22:00+02:00");
const ic2309 = gentRun("IC 2309", "2026-09-09T12:32:00+02:00");

// Real S1 1974 on 2026-10-25, Hove 01:47 -> Antwerpen-Centraal 02:02: its actuals fall in the repeated hour.
const hoveRoute = ["--from", "Hove", "--to", "Antwerpen-Centraal", "--dep", "01:47"];
const hoveServed = servedConns(
  connectionsUrl("Hove", "Antwerpen-Centraal", Date.parse("2026-10-25T01:47:00+02:00")),
  ttConn("S1 1974", ["Hove", "test:Hove", "2026-10-25T01:47:00+02:00"], ["Antwerpen-Centraal", "test:Antwerpen-Centraal", "2026-10-25T02:02:00+02:00"]),
);

// Saved by 917f250's check: the boarding time at Hove alone sits in the repeated hour.
const s1Doc = JSON.parse(fixture("@check-917f250-s1-1974.json"));
const s1BoardingOnly = (() => {
  const [record] = s1Doc.actuals.evidence;
  const later = "2026-10-25T03:09:26+01:00";
  return JSON.stringify({ ...s1Doc, actualArrival: later, actuals: { ...s1Doc.actuals, evidence: [{ ...record, alighting: { ...record.alighting, actual: later } }] } });
})();

// A store ingested before actual times in the repeated hour were read as missing: S1 1974's actuals placed
// by route order, plus a train entirely outside the hour. Built with main's own store code.
const oldNightStore = await (async () => {
  const scratch = mkdtempSync(join(tmpdir(), "sncb-golden-old-"));
  await run(["ingest", "--month", "2026-10", "--file", join(FIX, "infrabel/monthly-202610.csv"), "--store", scratch], { name: "x", served: pointsServed }, scratch, scratch);
  const real = new Map(
    readFileSync(join(FIX, "infrabel/monthly-202610.csv"), "utf8")
      .split("\n")
      .filter((l) => l.startsWith("25OCT2026,1,1974,"))
      .map((l) => l.split(","))
      .map((c) => [Number(c[7]), [c[11], c[13]].map((t) => (t ? brusselsToEpochSeconds("2026-10-25", t) : null))] as const),
  );
  let last = -Infinity;
  const routeOrder = (t: number | null) => {
    if (t === null) return null;
    if (repeatedHour(t) && t < last) t += 3600;
    return (last = t);
  };
  const day = (await readDay(scratch, "2026-10-25"))!;
  const s1 = day.trains.find((t) => t.number === "1974")!;
  const stops = s1.stops.map((s) => ({ ...s, actualArr: routeOrder(real.get(s.ptcar)![0]!), actualDep: routeOrder(real.get(s.ptcar)![1]!) }));
  const outside = {
    number: "9998",
    relation: "L 23",
    operator: "SNCB/NMBS",
    stops: [
      { ptcar: 139, plannedArr: null, plannedDep: Date.parse("2026-10-25T01:30:00+02:00") / 1000, actualArr: null, actualDep: Date.parse("2026-10-25T01:31:10+02:00") / 1000 },
      { ptcar: 732, plannedArr: Date.parse("2026-10-25T03:58:00+01:00") / 1000, plannedDep: null, actualArr: Date.parse("2026-10-25T03:59:50+01:00") / 1000, actualDep: null },
    ],
  };
  await writeDay(scratch, { ...day, trains: [...day.trains.filter((t) => t !== s1), { ...s1, stops }, outside] });
  const files = {
    "store/points.json": readFileSync(join(scratch, "points.json"), "utf8"),
    "store/days/2026-10-25.json.gz": "@gzip:" + gunzipSync(readFileSync(join(scratch, "days", "2026-10-25.json.gz"))).toString("utf8"),
  };
  rmSync(scratch, { recursive: true, force: true });
  return files;
})();

// One synthetic S32 2599 Puurs -> Antwerpen-Berchem, nothing cached, iRail answering with the given delay in
// seconds (0: no realtime), at --dep's instant and at the train's own departure and 30 min before.
const oneTrainArgs = (departure: string) => check("--date", departure.slice(0, 10), "--from", "Puurs", "--to", "Antwerpen-Berchem", "--dep", departure.slice(11, 16));
const oneTrainServed = (departure: string, arrival: string, delaySeconds: number): Served => {
  const depMs = Date.parse(departure);
  const end = (station: string, id: string, iso: string) => ({ ...ttEnd(station, id, iso, "S32 2599"), delay: String(delaySeconds) });
  const body = { status: 200, body: JSON.stringify({ connection: [{ departure: end("Puurs", "BE.NMBS.008822715", departure), arrival: end("Antwerpen-Berchem", BERCHEM_ID, arrival) }] }) };
  return {
    [connectionsUrl("Puurs", "Antwerpen-Berchem", brusselsToEpoch(departure.slice(0, 10), departure.slice(11, 16)))]: body,
    [connectionsUrl("BE.NMBS.008822715", BERCHEM_ID, depMs)]: body,
    [connectionsUrl("BE.NMBS.008822715", BERCHEM_ID, depMs - 30 * 60_000)]: body,
  };
};
const oneTrain = (name: string, departure: string, arrival: string, delaySeconds: number, ...extra: string[]): Step => ({
  name,
  irail: false,
  served: oneTrainServed(departure, arrival, delaySeconds),
  args: [...oneTrainArgs(departure), ...extra],
});
const AUTUMN_DEP = "2026-10-25T01:40:00+02:00";
const AUTUMN_ARR = "2026-10-25T01:50:00+02:00";

// Legacy documents edited from main's saved fixtures (claim.test.ts).
const mainDoc = () => JSON.parse(savedMain);
const directTrip = (date: string, departure: string, arrival: string, actualArrival: string) => {
  const doc = mainDoc();
  const [leg] = doc.planned.legs;
  const legs = [{ ...leg, from: { ...leg.from, planned: departure }, to: { ...leg.to, planned: arrival } }];
  return { ...doc, query: { ...doc.query, date }, planned: { ...doc.planned, departure, arrival, legs }, actualArrival, delayMinutes: 75, missedConnections: [], fastestAlternative: null };
};
const rolled = (() => {
  const doc = mainDoc();
  const [leg] = doc.planned.legs;
  const legs = [{ ...leg, from: { ...leg.from, planned: "2026-12-04T17:10:00+01:00" }, to: { ...leg.to, planned: "2026-12-04T17:30:00+01:00" } }];
  return {
    ...doc,
    planned: { ...doc.planned, departure: "2026-12-04T17:10:00+01:00", arrival: "2026-12-04T17:30:00+01:00", legs },
    actualArrival: "2026-12-05T17:00:00+01:00",
    arrivalBasis: "observed",
    delayMinutes: 1410,
    missedConnections: [],
    fastestAlternative: null,
    fasterIfOnTime: null,
  };
})();
const moved = (() => {
  const doc = JSON.parse(fixture("@check-917f250-puurs-2026-10-07.json"));
  const shift = Date.parse("2026-10-25T03:00:00+01:00") - Date.parse(doc.planned.departure);
  const out = JSON.parse(JSON.stringify(doc), (_, v) => (typeof v === "string" && /^2026-10-07T/.test(v) ? toIso(Date.parse(v) + shift) : v));
  out.query.date = "2026-10-25";
  return out;
})();
const movedInHour = (() => {
  const out = JSON.parse(JSON.stringify(moved));
  out.actuals.evidence[0].boarding.actual = "2026-10-25T02:55:00+02:00";
  return out;
})();
const provenanceIso = (() => {
  const doc = JSON.parse(fixture("@check-917f250-puurs-2026-10-07.json"));
  doc.actuals.source = "2026-10-25T03:15:00+01:00";
  return doc;
})();

// Real 2026-09-04: L 4881 due to leave Antoing 09:33 left 11:17:03; L 4882 reached Blaton 10:46:14.
const antoing = ["--date", "2026-09-04", "--from", "Antoing", "--to", "Blaton", "--dep", "09:33", "--ticket", "flex"];
const antoingServed = servedConns(
  connectionsUrl("Antoing", "Blaton", Date.parse("2026-09-04T09:33:00+02:00")),
  ttConn("L 4881", ["Antoing", "BE.NMBS.008885704", "2026-09-04T09:33:00+02:00"], ["Blaton", "BE.NMBS.008885001", "2026-09-04T09:46:00+02:00"]),
);

// Synthetic 2026-10-25 Antwerpen-Berchem -> Lier: S1 9501 leaves Berchem seconds early in the second
// instance (02:59:50+01:00), 90 min late at Lier; 917f250's store put the traveller onto S 9503.
type Times = [string | null, string | null];
const autumnStop = (ptcar: number, name: string, planned: Times, real: Times): SynthStop => ({ ptcar, name, planned, real });
const autumnSaved = (dep: string, arr: string, real: string, s9503: [string, string, string]): Group[] => {
  const rows = [
    ...monthlyRows("25OCT2026", "9501", "S 1", "SNCB/NMBS", [
      autumnStop(977, "PUURS", [null, "01:50:00"], [null, "01:52:00"]),
      autumnStop(139, "ANTWERPEN-BERCHEM", [`${dep}:00`, `${dep}:00`], ["02:59:50", "02:59:50"]),
      autumnStop(732, "LIER", [`${arr}:00`, null], [`${real}:00`, null]),
    ]),
    ...monthlyRows("25OCT2026", "9503", "S 1", "SNCB/NMBS", [
      autumnStop(139, "ANTWERPEN-BERCHEM", [null, s9503[0]], [null, s9503[1]]),
      autumnStop(732, "LIER", ["03:40:00", null], [s9503[2], null]),
    ]),
  ];
  const timetable = servedConns(
    connectionsUrl("Antwerpen-Berchem", "Lier", Date.parse(`2026-10-25T${dep}:00+01:00`)),
    ttConn("S1 9501", ["Antwerpen-Berchem", "test:Antwerpen-Berchem", `2026-10-25T${dep}:00+01:00`], ["Lier", "test:Lier", `2026-10-25T${arr}:00+01:00`]),
  );
  return [
    {
      name: `autumn-saved-${dep.replace(":", "")}`,
      steps: [
        ingestMonth("ingest", "2026-10", "$TMP/oct.csv", { files: { "oct.csv": csv(rows) } }),
        { name: "check-fresh", irail: false, served: timetable, args: check("--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", dep, "--ticket", "flex") },
        { name: "claim-fresh", args: ["claim", "--force"], stdinFrom: "check-fresh" },
      ],
    },
  ];
};

const groups: Group[] = [
  {
    name: "nostore",
    steps: [
      { name: "help", args: ["--help"] },
      { name: "no-command", args: [] },
      { name: "unknown-command", args: ["frobnicate"] },
      { name: "usage-unknown-option", args: ["check", "--foo"] },
      { name: "usage-unknown-option-inline", args: ["check", "--foo=1"] },
      { name: "usage-positional", args: ["check", "pos", "--foo"] },
      { name: "usage-missing-value", args: ["check", "--date"] },
      { name: "usage-boolean-value", args: ["claim", "--force=1"] },
      { name: "usage-ambiguous-value", args: ["check", "--from", "--to"] },
      { name: "usage-short-option", args: ["check", "-dx"] },
      { name: "usage-after-dashdash", args: ["check", "--", "--date"] },
      { name: "usage-lone-dash", args: ["scan", "-"] },
      { name: "usage-missing-date", args: ["check"] },
      { name: "usage-blank-date", args: check("--date", " ") },
      { name: "usage-no-such-date", args: check("--date", "2026-02-30", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06") },
      { name: "usage-bad-dep", args: check("--date=2026-12-04", "--from=Puurs", "--to", "Turnhout", "--dep", "25:00") },
      { name: "usage-bad-ticket", args: check(...ACCEPTANCE, "--ticket", "bogus") },
      { name: "usage-negative-price", args: check(...ACCEPTANCE, "--price=-1") },
      { name: "usage-bad-price", args: check(...ACCEPTANCE, "--price", "1_0") },
      { name: "usage-fractional-transfer", args: check(...ACCEPTANCE, "--min-transfer", "1.5") },
      { name: "dep-in-spring-gap", args: check("--date", "2026-03-29", "--from", "Puurs", "--to", "Turnhout", "--dep", "02:30") },
      { name: "observed-in-spring-gap", args: check("--date", "2026-03-29", "--from", "Puurs", "--to", "Turnhout", "--dep", "01:00", "--observed-arrival", "02:30") },
      { name: "delay-too-large", args: check(...ACCEPTANCE, "--delay", "S32 2567=1000000000000") },
      { name: "delay-malformed", args: check(...ACCEPTANCE, "--delay", "S32 2567") },
      { name: "actuals-unknown-key", args: check(...ACCEPTANCE, "--actuals", "-"), stdin: JSON.stringify({ trains: { "IC 4238": { arrivalDelai: 5 } } }) },
      { name: "actuals-bad-values", args: check(...ACCEPTANCE, "--actuals", "-"), stdin: JSON.stringify({ trains: { 4238: { arrivalDelay: "5" } } }) },
      { name: "actuals-bad-canceled", args: check(...ACCEPTANCE, "--actuals", "-"), stdin: JSON.stringify({ canceled: [1] }) },
      { name: "actuals-missing-file", args: check(...ACCEPTANCE, "--actuals", "$TMP/missing.json") },
      { name: "check-no-realtime", args: check(...ACCEPTANCE, "--ticket", "flex") },
      { name: "check-missed-transfer-25", args: check(...ACCEPTANCE, "--ticket", "flex", "--delay", "S32 2567=25") },
      { name: "check-via-lier-15", args: check(...ACCEPTANCE, "--ticket", "flex", "--delay", "S32 2567=15") },
      { name: "check-realtime", args: check("--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06") },
      { name: "check-forecast-unknown", now: "2026-12-06T10:00:00+01:00", args: check("--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06") },
      {
        name: "check-not-finished",
        now: "2026-12-06T10:00:00+01:00",
        args: check("--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--delay", "IC 4230=70"),
      },
      { name: "check-offline", args: check("--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--offline") },
      { name: "check-season-35", args: check(...ACCEPTANCE, "--ticket", "season", "--actuals", "$TMP/cert.json"), files: { "cert.json": certificate } },
      { name: "check-season-price", args: check(...ACCEPTANCE, "--ticket", "season", "--price", "10", "--actuals", "-"), stdin: certificate },
      { name: "check-observed-min", args: check(...ACCEPTANCE, "--delay", "S32 2567=25", "--observed-arrival", "19:30") },
      { name: "check-observed-only", args: check(...ACCEPTANCE, "--observed-arrival", "19:45") },
      { name: "price-negative-zero", args: check(...ACCEPTANCE, "--price=-0", "--min-transfer=-0") },
      { name: "price-overflow", args: check(...ACCEPTANCE, ...LATE_25, "--ticket", "season", "--price=1e308") },
      { name: "price-half-cent", args: check(...ACCEPTANCE, ...LATE_25, "--price=0.004999999999999999") },
      { name: "price-huge-hex", args: check(...ACCEPTANCE, "--price=0x10000000000000000") },
      { name: "actuals-infinite", args: check(...ACCEPTANCE, "--actuals", "-"), stdin: '{"trains":{"IC 4238":{"arrivalDelay":1e400}}}' },
      { name: "actuals-line-separator", args: check(...ACCEPTANCE, "--actuals", "-"), stdin: JSON.stringify({ source: "cert\u2028line\u2029para", trains: { "IC 4238": { arrivalDelay: 5 } } }) },
      { name: "price-signed-hex", args: check(...ACCEPTANCE, "--price=0x+10") },
      { name: "claim-infinite-delay", args: ["claim"], stdin: savedMain.replace('"delayMinutes": 60', '"delayMinutes": 1e400') },
      { name: "claim-infinite-delay-below", args: ["claim"], stdin: savedMain.replace('"delayMinutes": 60', '"delayMinutes": -1e400').replace('"reached": true', '"reached": false') },
      { name: "claim-branch-infrabel-planned", args: ["claim", "--check", "$FIX/check-branch-infrabel-planned.json"] },
      { name: "claim-917f250-s1-1974", args: ["claim", "--check", "$FIX/check-917f250-s1-1974.json"] },
      { name: "claim-917f250-s1-1974-forced", args: ["claim", "--force", "--check", "$FIX/check-917f250-s1-1974.json"] },
      { name: "claim-s1-1974-boarding-only", args: ["claim"], stdin: s1BoardingOnly },
      { name: "claim-917f250-puurs-2026-10-07", args: ["claim", "--check", "$FIX/check-917f250-puurs-2026-10-07.json"] },
      { name: "claim-actual-arrival-not-instant", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "19:38" }) },
      { name: "claim-evidence-not-instant", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actuals: { evidence: [{ boarding: { actual: 5 }, alighting: null }] } }) },
      { name: "claim-iso-minutes-utc", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-12-04T18:38Z" }) },
      { name: "claim-iso-local-no-offset", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-12-04T19:38:00.5" }) },
      { name: "claim-iso-year-month", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-12" }) },
      { name: "claim-iso-day-normalized", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-02-30T12:00Z" }) },
      { name: "claim-iso-day-32", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-02-32T12:00Z" }) },
      { name: "claim-iso-hour-24-fraction", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-12-04T24:00:00.0001Z" }) },
      { name: "claim-iso-beyond-time-range", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "+275760-09-13T00:00:00.001Z" }) },
      { name: "claim-iso-bad-month", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actualArrival: "2026-13-04T19:38Z" }) },
      { name: "claim-iso-evidence-repeated-hour", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), actuals: { evidence: [{ boarding: { actual: "2026-10-25T00:30Z" }, alighting: null }] } }) },
      oneTrain("observed-repeated-hour", AUTUMN_DEP, AUTUMN_ARR, 0, "--offline", "--observed-arrival", "02:30"),
      oneTrain("observed-after-repeated-hour", AUTUMN_DEP, AUTUMN_ARR, 0, "--offline", "--observed-arrival", "03:30"),
      oneTrain("observed-later-than-computed", "2026-10-25T00:10:00+02:00", "2026-10-25T00:20:00+02:00", 4200, "--ticket", "flex", "--observed-arrival", "02:10"),
      { name: "claim-observed-later-than-computed", args: ["claim"], stdinFrom: "observed-later-than-computed" },
      oneTrain("observed-nearest-plan", "2026-10-25T02:50:00+02:00", "2026-10-25T02:00:00+01:00", 0, "--offline", "--ticket", "flex", "--observed-arrival", "02:10"),
      { name: "claim-observed-nearest-plan", args: ["claim"], stdinFrom: "observed-nearest-plan" },
      oneTrain("observed-past-midnight", "2026-12-04T23:30:00+01:00", "2026-12-04T23:55:00+01:00", 0, "--offline", "--observed-arrival", "00:20"),
      oneTrain("observed-departure-minute", "2026-12-04T17:10:20+01:00", "2026-12-04T17:30:00+01:00", 0, "--offline", "--ticket", "flex", "--observed-arrival", "17:10"),
      { name: "claim-observed-departure-minute", args: ["claim"], stdinFrom: "observed-departure-minute" },
      oneTrain("observed-before-due", "2026-12-04T17:10:20+01:00", "2026-12-04T17:30:00+01:00", 0, "--offline", "--observed-arrival", "17:00"),
      oneTrain("observed-before-actual-departure", "2026-12-04T17:10:00+01:00", "2026-12-04T17:30:00+01:00", 1800, "--observed-arrival", "17:35"),
      oneTrain("observed-over-12h", "2026-12-04T01:40:00+01:00", "2026-12-04T01:50:00+01:00", 0, "--offline", "--observed-arrival", "14:00"),
      oneTrain("observed-spring-gap-next-day", "2026-03-28T23:40:00+01:00", "2026-03-28T23:55:00+01:00", 0, "--offline", "--observed-arrival", "02:30"),
      oneTrain("autumn-realtime", AUTUMN_DEP, AUTUMN_ARR, 4320, "--ticket", "flex"),
      { name: "claim-autumn-realtime", args: ["claim"], stdinFrom: "autumn-realtime" },
      { name: "claim-autumn-realtime-legacy-copy", args: ["claim"], stdinFrom: "autumn-realtime", stdinEdit: ({ rulesVersion: _, ...doc }) => doc },
      { name: "claim-legacy-over-12h", args: ["claim"], stdin: JSON.stringify(rolled) },
      { name: "claim-legacy-12h-bound", args: ["claim"], stdin: JSON.stringify({ ...rolled, actualArrival: "2026-12-05T05:30:00+01:00", delayMinutes: 720 }) },
      { name: "claim-v2-over-12h", args: ["claim"], stdin: JSON.stringify({ ...rolled, rulesVersion: 2, certainty: { definite: true, reasons: [], nextSteps: [] } }) },
      { name: "claim-v1-over-12h", args: ["claim"], stdin: JSON.stringify({ ...rolled, rulesVersion: 1, certainty: { definite: true, reasons: ["kept"] } }) },
      { name: "claim-legacy-window", args: ["claim"], stdin: JSON.stringify(directTrip("2026-10-25", "2026-10-25T01:40:00+02:00", "2026-10-25T01:50:00+02:00", "2026-10-25T03:05:00+01:00")) },
      { name: "claim-legacy-day-before", args: ["claim"], stdin: JSON.stringify(directTrip("2026-10-24", "2026-10-24T01:40:00+02:00", "2026-10-24T01:50:00+02:00", "2026-10-24T03:05:00+02:00")) },
      { name: "claim-legacy-moved", args: ["claim"], stdin: JSON.stringify(moved) },
      { name: "claim-legacy-moved-boarding-in-hour", args: ["claim", "--force"], stdin: JSON.stringify(movedInHour) },
      { name: "claim-provenance-iso", args: ["claim"], stdin: JSON.stringify(provenanceIso) },
      { name: "claim-917f250-autumn-boarded-early", args: ["claim", "--check", "$FIX/check-917f250-autumn-boarded-early.json"] },
      { name: "claim-917f250-autumn-left-early", args: ["claim", "--force", "--check", "$FIX/check-917f250-autumn-left-early.json"] },
      { name: "claim-negative-zero", args: ["claim", "--force"], stdin: savedMain.replace('"delayMinutes": 60', '"delayMinutes": -0') },
      { name: "check-canceled-manual", args: check(...ACCEPTANCE, "--actuals", "-", "--delay", "XYZ 1=5"), stdin: JSON.stringify({ canceled: ["IC 4238", "Q 9"] }) },
      { name: "check-no-match", args: check("--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:10") },
      { name: "check-unmapped-irail", args: check("--date", "2026-12-03", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06") },
      { name: "check-yesterday-advice", now: "2026-12-05T21:00:00+01:00", args: check(...ACCEPTANCE) },
      { name: "check-late-25-definite", args: check(...ACCEPTANCE, "--ticket", "flex", ...LATE_25) },
      { name: "claim-eligible", args: ["claim"], stdinFrom: "check-late-25-definite" },
      { name: "claim-text", args: ["claim", "--format", "text"], stdinFrom: "check-late-25-definite" },
      { name: "claim-departure-not-instant", args: ["claim"], stdinFrom: "check-late-25-definite", stdinEdit: (d) => ({ ...d, planned: { ...d.planned, departure: "17:06" } }) },
      { name: "claim-rules-version-string", args: ["claim"], stdinFrom: "check-late-25-definite", stdinEdit: (d) => ({ ...d, rulesVersion: "2" }) },
      { name: "claim-rules-version-without-certainty", args: ["claim"], stdinFrom: "check-late-25-definite", stdinEdit: ({ certainty: _, ...d }) => d },
      { name: "claim-rules-version-fraction", args: ["claim"], stdinFrom: "check-late-25-definite", stdinEdit: (d) => ({ ...d, rulesVersion: 2.5 }) },
      { name: "claim-not-definite", args: ["claim"], stdinFrom: "check-missed-transfer-25" },
      { name: "claim-not-definite-forced", args: ["claim", "--force"], stdinFrom: "check-missed-transfer-25" },
      { name: "claim-not-definite-forced-text", args: ["claim", "--force", "--format", "text"], stdinFrom: "check-missed-transfer-25" },
      { name: "claim-saved-by-main", args: ["claim", "--check", "$FIX/check-main-349f23c.json"] },
      { name: "claim-bad-certainty", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), certainty: { definite: "yes", reasons: [] } }) },
      { name: "claim-certainty-reasons-not-strings", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), certainty: { definite: false, reasons: [1] } }) },
      { name: "claim-saved-not-definite", args: ["claim"], stdin: JSON.stringify({ ...JSON.parse(savedMain), certainty: { definite: false, reasons: ["a", "b"] } }) },
      { name: "claim-below-threshold", args: ["claim", "--check", "-"], stdinFrom: "check-via-lier-15" },
      { name: "claim-unknown-arrival", args: ["claim"], stdinFrom: "check-no-realtime" },
      { name: "claim-forced", args: ["claim", "--force"], stdinFrom: "check-via-lier-15" },
      { name: "claim-forced-text", args: ["claim", "--force", "--format", "text"], stdinFrom: "check-no-realtime" },
      { name: "claim-bad-format", args: ["claim", "--format", "xml"], stdinFrom: "check-missed-transfer-25" },
      { name: "claim-error-input", args: ["claim"], stdin: '{"error":{"code":"usage"}}' },
      { name: "claim-not-json", args: ["claim"], stdin: "not json" },
      { name: "claim-not-a-check", args: ["claim"], stdin: '{"schema":"sncb-delay/check@1","planned":{"legs":[{}]}}' },
      { name: "claim-missing-file", args: ["claim", "--check", "$TMP/none.json"] },
      { name: "ingest-not-published", args: ["ingest", "--month", "2026-12", "--store", "$TMP/s"], served: { ...pointsServed, [monthlyUrl("2026-12")]: { status: 404 } } },
      { name: "ingest-download-error", args: ["ingest", "--month", "2026-11", "--store", "$TMP/s"], served: { ...pointsServed, [monthlyUrl("2026-11")]: { status: 503 } } },
      { name: "ingest-points-error", args: ["ingest", "--month", "2026-11", "--store", "$TMP/p"], served: { [POINTS_URL]: { status: 500 } } },
      { name: "ingest-neither", args: ["ingest", "--store", "$TMP/s"] },
      { name: "ingest-both", args: ["ingest", "--month", "2026-10", "--yesterday"] },
      { name: "ingest-bad-month", args: ["ingest", "--month", "2026-13"] },
      { name: "scan-over-366-days", args: ["scan", "--from", "A", "--to", "B", "--dep", "17:06", "--since", "2025-01-01", "--until", "2026-01-02"] },
      { name: "scan-inverted", args: ["scan", "--from", "A", "--to", "B", "--dep", "17:06", "--since", "2026-10-02", "--until", "2026-10-01"] },
      { name: "scan-bad-weekdays", args: ["scan", "--from", "A", "--to", "B", "--dep", "17:06", "--since", "2026-10-01", "--until", "2026-10-02", "--weekdays", "mon,funday"] },
      { name: "scan-no-store", args: ["scan", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-12-03", "--until", "2026-12-04", "--weekdays", " Thu , FRI"] },
    ],
  },
  {
    name: "cached",
    steps: [
      ingestMonth("ingest-september", "2026-09", "$FIX/infrabel/monthly-202609.csv"),
      ingestMonth("ingest-october", "2026-10", "$FIX/infrabel/monthly-202610.csv"),
      ingestMonth("ingest-october-again", "2026-10", "$FIX/infrabel/monthly-202610.csv", { now: "2026-12-06T10:00:00+01:00" }),
      { name: "store", dump: true },
      { name: "check-official-2026-10-15", args: check(...trip("2026-10-15")) },
      { name: "check-cached-alternative", args: check(...trip("2026-10-15"), "--delay", "S32 2567=15") },
      { name: "check-cached-observed", args: check(...trip("2026-10-15"), "--observed-arrival", "18:30") },
      { name: "check-cached-computed-beats-observed", args: check(...trip("2026-10-15"), "--delay", "IC 4238=2", "--observed-arrival", "19:30") },
      { name: "check-cached-observed-later", args: check(...trip("2026-10-15"), "--observed-arrival", "19:30") },
      { name: "check-early-own-train", irail: false, served: veurneTimetable, args: check(...veurne) },
      { name: "claim-early-own-train", args: ["claim", "--format", "text"], stdinFrom: "check-early-own-train" },
      { name: "check-cached-canceled-boarding", args: check(...trip("2026-10-06"), "--ticket", "flex") },
      { name: "check-cached-60-24", args: check(...trip("2026-10-07"), "--ticket", "flex", "--price", "17.3") },
      { name: "check-cached-september", args: check(...trip("2026-09-15")) },
      { name: "check-cached-irail-down", irail: false, args: check(...trip("2026-10-15")) },
      { name: "check-cached-itinerary-unknown", irail: false, args: check(...trip("2026-10-07")) },
      { name: "check-cached-no-departure", args: check(...trip("2026-10-10")) },
      { name: "check-station-exact", irail: false, args: check("--date", "2026-10-15", "--from", "antwerpen-berchem", "--to", "LIER", "--dep", "18:04") },
      { name: "check-station-french", irail: false, args: check("--date", "2026-10-15", "--from", "Anvers-Berchem", "--to", "Turnhout", "--dep", "17:52") },
      { name: "check-antoing", irail: false, served: antoingServed, args: check(...antoing) },
      { name: "claim-antoing", args: ["claim"], stdinFrom: "check-antoing" },
      { name: "check-antoing-observed-1046", irail: false, served: antoingServed, args: check(...antoing, "--observed-arrival", "10:46") },
      { name: "claim-antoing-observed-1046", args: ["claim"], stdinFrom: "check-antoing-observed-1046" },
      { name: "check-antoing-observed-1045", irail: false, served: antoingServed, args: check(...antoing, "--observed-arrival", "10:45") },
      { name: "check-gent-infrabel-plan", irail: false, args: gent },
      { name: "check-gent-irail-ic2810-first", irail: false, served: servedConns(gentUrl, ic2810, ic2309), args: gent },
      { name: "check-gent-irail-ic2309-first", irail: false, served: servedConns(gentUrl, ic2309, ic2810), args: gent },
      { name: "check-s1-1974", irail: false, served: hoveServed, args: check("--date", "2026-10-25", ...hoveRoute) },
      { name: "claim-s1-1974", args: ["claim"], stdinFrom: "check-s1-1974" },
      { name: "scan-s1-1974", irail: false, served: hoveServed, args: ["scan", ...hoveRoute, "--since", "2026-10-25", "--until", "2026-10-25"] },
      { name: "check-station-unknown", irail: false, args: check("--date", "2026-10-15", "--from", "Berchem", "--to", "Lier", "--dep", "18:04") },
      { name: "check-no-day-advice", args: check(...ACCEPTANCE) },
      {
        name: "scan-october",
        args: ["scan", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-10-05", "--until", "2026-10-12", "--weekdays", "mon,tue,wed,sat", "--ticket", "season", "--price", "12.5"],
      },
      { name: "scan-itinerary-unknown", irail: false, args: ["scan", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-10-07", "--until", "2026-10-07"] },
      ingestMonth("ingest-wrong-month", "2026-11", "$FIX/infrabel/monthly-202610.csv"),
      ingestMonth("ingest-missing-file", "2026-10", "$TMP/missing.csv"),
      ingestMonth("ingest-directory", "2026-10", "$STORE"),
    ],
  },
  {
    name: "derived",
    steps: [
      ingestMonth("ingest", "2026-12", "$TMP/dec.csv", {
        files: {
          "dec.csv": csv([
            ...berchemLierRun("03DEC2026", "9201", "IC 30", "10:15:00", "11:20:00"),
            ...berchemLierRun("04DEC2026", "9201", "IC 30", "10:15:00", "10:50:00"),
            ...berchemLierRun("02DEC2026", "9201", "IC 30", "10:15:00", "11:20:00"),
            ...berchemLierRun("02DEC2026", "9203", "L 23", "10:40:00", "11:25:00"),
          ]),
        },
      }),
      { name: "check-65-not-proof", irail: false, args: berchemLierDep("2026-12-03") },
      { name: "check-35-not-proof", irail: false, args: berchemLierDep("2026-12-04") },
      { name: "scan", irail: false, args: ["scan", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--since", "2026-12-03", "--until", "2026-12-04"] },
      { name: "check-derived-other-first-train", irail: false, args: berchemLierDep("2026-12-02") },
      { name: "check-timetable-first-train", irail: false, served: derivedTimetable, args: berchemLierDep("2026-12-02") },
      { name: "claim-derived", args: ["claim"], stdinFrom: "check-derived-other-first-train" },
      { name: "claim-derived-forced", args: ["claim", "--force"], stdinFrom: "check-derived-other-first-train" },
    ],
  },
  {
    name: "wall-minute",
    steps: [
      ingestMonth("ingest", "2026-10", "$TMP/oct.csv", { files: { "oct.csv": csv(wallMinuteRows) } }),
      { name: "check-planned-seconds", irail: false, args: check("--date", "2026-10-20", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "20:22") },
      { name: "check-repeated-minute", irail: false, args: check("--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "02:03") },
      { name: "scan-repeated-minute", irail: false, args: ["scan", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "02:03", "--since", "2026-10-25", "--until", "2026-10-25"] },
    ],
  },
  {
    name: "irail-repeated-hour",
    steps: [
      { name: "check-first-then-second", irail: false, served: servedConns(noordUrl, s1996, s1998), args: check("--date", "2026-10-25", ...noordRoute) },
      { name: "scan-first-then-second", irail: false, served: servedConns(noordUrl, s1996, s1998), args: ["scan", ...noordRoute, "--since", "2026-10-25", "--until", "2026-10-25"] },
      { name: "check-second-then-first", irail: false, served: servedConns(noordUrl, s1998, s1996), args: check("--date", "2026-10-25", ...noordRoute) },
      { name: "scan-second-then-first", irail: false, served: servedConns(noordUrl, s1998, s1996), args: ["scan", ...noordRoute, "--since", "2026-10-25", "--until", "2026-10-25"] },
      { name: "check-same-instant", irail: false, served: servedConns(noordUrl, s1996, s1990), args: check("--date", "2026-10-25", ...noordRoute) },
      { name: "check-same-minute-earlier-second", irail: false, served: servedConns(noordUrl, s1996, s1990early), args: check("--date", "2026-10-25", ...noordRoute) },
      { name: "check-same-minute-earlier-first", irail: false, served: servedConns(noordUrl, s1990early, s1996), args: check("--date", "2026-10-25", ...noordRoute) },
    ],
  },
  {
    name: "missing-official-times",
    steps: [
      ingestMonth("ingest", "2026-12", "$TMP/dec.csv", { files: { "dec.csv": csv(gapRows) } }),
      ...gapDates.map((date): Step => ({ name: `check-${date}`, irail: false, served: gapServed, args: berchemLierDep(date) })),
      { name: "claim-2026-12-01", args: ["claim"], stdinFrom: "check-2026-12-01" },
      { name: "claim-2026-12-02", args: ["claim"], stdinFrom: "check-2026-12-02" },
      { name: "claim-2026-12-05", args: ["claim"], stdinFrom: "check-2026-12-05" },
      { name: "scan", irail: false, served: gapServed, args: ["scan", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--since", "2026-12-01", "--until", "2026-12-05"] },
    ],
  },
  {
    name: "reroute-missing-departure",
    steps: [
      ingestMonth("ingest", "2026-09", "$TMP/sep.csv", { files: { "sep.csv": blankedSep } }),
      { name: "check", irail: false, served: veurneTimetable, args: check(...veurne, "--min-transfer", "12") },
      { name: "claim", args: ["claim"], stdinFrom: "check" },
      { name: "scan", irail: false, served: veurneTimetable, args: ["scan", ...veurne.slice(2), "--min-transfer", "12", "--since", "2026-09-16", "--until", "2026-09-16"] },
    ],
  },
  replaceGroup("replace-day1-d1", oldDay("ruwe-gegevens-van-stiptheid-d-1")),
  replaceGroup("replace-day1-monthly", oldDay("Data_raw_punctuality_202612.csv")),
  replaceGroup("replace-not-gzip", "garbage"),
  {
    name: "replace-day1-by-month",
    steps: [
      { name: "check-refused", args: check("--date", "2026-12-05", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"), files: { "store/days/2026-12-05.json.gz": oldDay("ruwe-gegevens-van-stiptheid-d-1") } },
      ingestMonth("ingest-month", "2026-12", "$TMP/input.csv", { files: { "input.csv": csv(train4238("05DEC2026")) } }),
      { name: "store", dump: true },
    ],
  },
  {
    name: "ticket-validity",
    steps: [
      ingestMonth("ingest", "2026-12", "$TMP/dec.csv", {
        files: {
          "dec.csv": csv([
            ...monthlyRows("01DEC2026", "9001", "IC 30", "SNCB/NMBS", validityLeg(["10:00:00", "10:50:00"], ["10:15:00", "11:20:00"])),
            ...monthlyRows("01DEC2026", "9435", "EURST", "THI-FACT", validityLeg(["10:05:00", "10:05:00"], ["10:20:00", "10:20:00"])),
            ...monthlyRows("01DEC2026", "9500", "TGV", "SNCB/NMBS", validityLeg(["10:06:00", "10:06:00"], ["10:21:00", "10:21:00"])),
            ...monthlyRows("01DEC2026", "9002", "L 23", "SNCB/NMBS", validityLeg(["10:30:00", "10:30:00"], ["10:45:00", "10:45:00"])),
            ...monthlyRows("02DEC2026", "9001", "IC 30", "SNCB/NMBS", validityLeg(["10:00:00", "10:50:00"], ["10:15:00", "11:20:00"])),
            ...monthlyRows("02DEC2026", "9600", "ICE", "SNCB/NMBS", validityLeg(["10:05:00", "10:05:00"], ["10:25:00", "10:25:00"])),
            ...monthlyRows("03DEC2026", "9001", "IC 30", "SNCB/NMBS", validityLeg(["10:00:00", "10:50:00"], ["10:15:00", "11:20:00"])),
            ...monthlyRows("03DEC2026", "9601", "ICE\u00a010", "SNCB/NMBS", validityLeg(["10:05:00", "10:05:00"], ["10:25:00", "10:25:00"])),
          ]),
        },
      }),
      { name: "store", dump: true },
      { name: "check-domestic-only", irail: false, args: check("--date", "2026-12-01", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
      { name: "check-no-ice-unicode-space", irail: false, args: check("--date", "2026-12-03", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
      { name: "check-no-ice", irail: false, args: check("--date", "2026-12-02", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
    ],
  },
  {
    name: "older-day-file",
    steps: [
      {
        name: "check",
        args: check(...trip("2026-10-15")),
        files: {
          "store/points.json": `${JSON.stringify({ schema: "sncb-delay/points@1", points: JSON.parse(fixture("@infrabel/points.json")) })}\n`,
          "store/days/2026-10-15.json.gz": "@gzip:" + JSON.stringify({ schema: "sncb-delay/day@1", date: "2026-10-15", dataset: "Data_raw_punctuality_202610.csv", url: "u", license: "CC0 1.0", ingestedAt: "t", trains: [["4238", "IC 30", [[139, 1, 1, 1, 1]]]] }),
        },
      },
    ],
  },
  { name: "timetable-assumption", steps: [
    { name: "check", irail: false, served: assumptionServed, args: check("--date", "2026-12-05", "--from", "Antwerpen-Berchem", "--to", "Turnhout", "--dep", "10:00") },
    { name: "scan", irail: false, served: assumptionServed, args: ["scan", "--from", "Antwerpen-Berchem", "--to", "Turnhout", "--dep", "10:00", "--since", "2026-12-05", "--until", "2026-12-05"] },
  ] },
  {
    name: "d1",
    steps: [
      { name: "ingest-yesterday", args: ["ingest", "--yesterday", "--store", "$STORE"], served: { ...pointsServed, [D1_URL]: { status: 200, body: "@infrabel/d1.csv" } } },
      { name: "store-inferred", dump: true },
      ingestMonth("ingest-month", "2026-12", "$TMP/input.csv", { files: { "input.csv": csv(train4238("05DEC2026")) } }),
      { name: "ingest-yesterday-again", args: ["ingest", "--yesterday", "--store", "$STORE"], served: { ...pointsServed, [D1_URL]: { status: 200, body: "@infrabel/d1.csv" } } },
      { name: "store-monthly", dump: true },
    ],
  },
  ...autumnSaved("03:00", "03:30", "05:00", ["02:25:00", "02:30:00", "04:30:00"]),
  ...autumnSaved("03:02", "03:32", "05:02", ["03:01:00", "03:01:00", "04:32:00"]),
  {
    name: "repeated-hour-old-file",
    steps: [
      { name: "store", dump: true, files: oldNightStore },
      { name: "check-s1-1974", irail: false, served: hoveServed, args: check("--date", "2026-10-25", ...hoveRoute) },
      { name: "claim-s1-1974", args: ["claim"], stdinFrom: "check-s1-1974" },
      { name: "scan-s1-1974", irail: false, served: hoveServed, args: ["scan", ...hoveRoute, "--since", "2026-10-25", "--until", "2026-10-25"] },
      { name: "check-outside-hour", irail: false, args: check("--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "01:30") },
    ],
  },
  {
    name: "autumn-night-monthly",
    steps: [
      ingestMonth("ingest", "2026-10", "$TMP/input.csv", {
        files: {
          "input.csv": csv([
            ...monthlyRows("25OCT2026", "1974", "S1", "SNCB/NMBS", night),
            ...monthlyRows("25OCT2026", "9999", "L 23", "SNCB/NMBS", lateNight),
            ...monthlyRows("25OCT2026", "9998", "L 23", "SNCB/NMBS", earlyNight),
          ]),
        },
      }),
      { name: "store", dump: true },
      { name: "check-early-train", irail: false, args: check("--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "01:30") },
      { name: "check-night-train", irail: false, args: check("--date", "2026-10-25", "--from", "Puurs", "--to", "Antwerpen-Centraal", "--dep", "00:49") },
      { name: "check-late-train", irail: false, args: check("--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "02:30") },
    ],
  },
  {
    name: "autumn-night-d1",
    steps: [
      {
        name: "ingest",
        now: "2026-10-26T09:00:00+01:00",
        args: ["ingest", "--yesterday", "--file", "$TMP/d1.csv", "--store", "$STORE", "--refresh-points"],
        served: pointsServed,
        files: { "d1.csv": csv([...d1Rows("1974", "S1", night), ...d1Rows("9999", "L 23", lateNight), ...d1Rows("9998", "L 23", earlyNight), "2026-10-25,77,X,SNCB/NMBS,,,,,,,,X: A -> B,NOWHERE STATION,,,,,"], D1_HEADER) },
      },
      { name: "store", dump: true },
    ],
  },
  {
    name: "merge",
    steps: [
      ingestMonth("ingest", "2026-12", "$TMP/input.csv", { files: { "input.csv": csv([...train4238("01DEC2026", "1"), ...train4238("02DEC2026", "2"), ...train4238("01DEC2026", "3")]) } }),
      { name: "store", dump: true },
    ],
  },
  {
    name: "download",
    steps: [
      { name: "ingest", args: ["ingest", "--month", "2026-10", "--store", "$STORE"], served: { ...pointsServed, [monthlyUrl("2026-10")]: { status: 200, body: "@infrabel/monthly-202610.csv" } } },
      { name: "store", dump: true },
    ],
  },
];

function resolveServed(served: Served = {}): Served {
  return Object.fromEntries(Object.entries(served).map(([url, r]) => [url, { status: r.status, ...(r.body === undefined ? {} : { body: fixture(r.body) }) }]));
}

function fakeFetch(served: Served, irail: boolean) {
  return async (url: string, _init: { headers: Record<string, string> }) => {
    const extra = served[url];
    if (extra) {
      const body = extra.body ?? "";
      return { status: extra.status, text: async () => body, body: chunked(body) };
    }
    const name = byUrl.get(url);
    if (!name || !irail) throw new Error(`unmapped iRail request in test: ${url}`);
    const text = readFileSync(join(FIX, `irail/${name}.json`), "utf8");
    return { status: 200, text: async () => text };
  };
}

// Day files decoded, points.json as written: what a reader of the store sees.
export function dumpStore(store: string): string {
  const out: string[] = [];
  const days = join(store, "days");
  for (const file of readdirSync(days).sort()) out.push(`== days/${file}`, gunzipSync(readFileSync(join(days, file))).toString("utf8"));
  out.push("== points.json", readFileSync(join(store, "points.json"), "utf8"));
  return `${out.join("\n")}\n`;
}

async function run(args: string[], step: Step, tmp: string, store: string): Promise<{ code: number; stdout: string }> {
  let stdout = "";
  const write = process.stdout.write.bind(process.stdout);
  process.stdout.write = ((chunk: string) => ((stdout += chunk), true)) as typeof process.stdout.write;
  let code: number;
  try {
    code = await main(args, {
      fetch: fakeFetch(resolveServed(step.served), step.irail ?? true),
      minIntervalMs: 0,
      now: () => Date.parse(step.now ?? NOW),
      storeDir: store,
      readInput: async (p) => (p === "-" ? (step.stdin ?? "") : readFile(p, "utf8")),
    });
  } finally {
    process.stdout.write = write;
  }
  return { code, stdout };
}

const expand = (s: string, tmp: string, store: string) => s.replaceAll("$FIX", FIX).replaceAll("$STORE", store).replaceAll("$TMP", tmp);
const unexpand = (s: string, tmp: string, store: string) => s.replaceAll(store, "$STORE").replaceAll(tmp, "$TMP").replaceAll(FIX, "$FIX");

rmSync(OUT, { recursive: true, force: true });
mkdirSync(OUT, { recursive: true });
const spec: Group[] = [];
for (const group of groups) {
  const tmp = mkdtempSync(join(tmpdir(), "sncb-golden-"));
  const store = join(tmp, "store");
  const outputs = new Map<string, string>();
  mkdirSync(join(OUT, group.name));
  const steps: Step[] = [];
  for (const step of group.steps) {
    for (const [name, content] of Object.entries(step.files ?? {})) {
      const path = join(tmp, name);
      mkdirSync(join(path, ".."), { recursive: true });
      writeFileSync(path, content.startsWith("@gzip:") ? gzipSync(content.slice(6)) : fixture(content));
    }
    if (step.stdinFrom) {
      const text = unexpand(outputs.get(step.stdinFrom)!, tmp, store);
      step.stdin = step.stdinEdit ? JSON.stringify(step.stdinEdit(JSON.parse(text))) : text;
    }
    let text: string;
    if (step.dump) text = unexpand(dumpStore(store), tmp, store);
    else {
      const { code, stdout } = await run(step.args!.map((a) => expand(a, tmp, store)), { ...step, stdin: step.stdin && expand(step.stdin, tmp, store) }, tmp, store);
      text = unexpand(stdout, tmp, store);
      outputs.set(step.name, stdout);
      text = `exit ${code}\n${text}`;
    }
    writeFileSync(join(OUT, group.name, `${step.name}.out`), text);
    const { stdinFrom: _, stdinEdit: __, ...resolved } = step;
    steps.push(resolved);
  }
  spec.push({ name: group.name, steps });
  rmSync(tmp, { recursive: true, force: true });
}
writeFileSync(join(OUT, "scenarios.json"), `${JSON.stringify(spec, null, 1)}\n`);
console.log(`wrote ${spec.reduce((n, g) => n + g.steps.length, 0)} scenarios to ${OUT}`);
