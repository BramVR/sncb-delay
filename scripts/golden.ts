// Records the TypeScript CLI's exact output (stdout + exit code) for every scenario the TS test suite
// covers, so the Go port replays the same scenarios and must print byte-identical results.
// Usage: node scripts/golden.ts   (writes internal/sncb/testdata/golden/)
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { main } from "../src/cli.ts";
import { D1_URL, monthlyUrl, POINTS_URL } from "../src/infrabel.ts";
import { connectionsUrl } from "../src/irail.ts";
import { chunked, monthlyRows, type SynthStop } from "../test/helpers.ts";

const ROOT = new URL("../", import.meta.url).pathname;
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

const berchemLier = (date: string, arrival: string) =>
  monthlyRows(date, "9201", "IC 30", "SNCB/NMBS", [
    { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, "10:00:00"], real: [null, "10:00:00"] },
    { ptcar: 732, name: "LIER", planned: ["10:15:00", null], real: [arrival, null] },
  ]);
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
      { name: "check-canceled-manual", args: check(...ACCEPTANCE, "--actuals", "-", "--delay", "XYZ 1=5"), stdin: JSON.stringify({ canceled: ["IC 4238", "Q 9"] }) },
      { name: "check-no-match", args: check("--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:10") },
      { name: "check-unmapped-irail", args: check("--date", "2026-12-03", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06") },
      { name: "check-yesterday-advice", now: "2026-12-05T21:00:00+01:00", args: check(...ACCEPTANCE) },
      { name: "claim-eligible", args: ["claim"], stdinFrom: "check-missed-transfer-25" },
      { name: "claim-text", args: ["claim", "--format", "text"], stdinFrom: "check-missed-transfer-25" },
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
      { name: "check-cached-canceled-boarding", args: check(...trip("2026-10-06"), "--ticket", "flex") },
      { name: "check-cached-60-24", args: check(...trip("2026-10-07"), "--ticket", "flex", "--price", "17.3") },
      { name: "check-cached-september", args: check(...trip("2026-09-15")) },
      { name: "check-cached-irail-down", irail: false, args: check(...trip("2026-10-15")) },
      { name: "check-cached-itinerary-unknown", irail: false, args: check(...trip("2026-10-07")) },
      { name: "check-cached-no-departure", args: check(...trip("2026-10-10")) },
      { name: "check-station-exact", irail: false, args: check("--date", "2026-10-15", "--from", "antwerpen-berchem", "--to", "LIER", "--dep", "18:04") },
      { name: "check-station-french", irail: false, args: check("--date", "2026-10-15", "--from", "Anvers-Berchem", "--to", "Turnhout", "--dep", "17:52") },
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
      ingestMonth("ingest", "2026-12", "$TMP/dec.csv", { files: { "dec.csv": csv([...berchemLier("03DEC2026", "11:20:00"), ...berchemLier("04DEC2026", "10:50:00")]) } }),
      { name: "check-lower-bound", irail: false, args: check("--date", "2026-12-03", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
      { name: "check-not-proof", irail: false, args: check("--date", "2026-12-04", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
      { name: "scan", irail: false, args: ["scan", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--since", "2026-12-03", "--until", "2026-12-04"] },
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
          ]),
        },
      }),
      { name: "store", dump: true },
      { name: "check-domestic-only", irail: false, args: check("--date", "2026-12-01", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00") },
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
  {
    name: "autumn-night-monthly",
    steps: [
      ingestMonth("ingest", "2026-10", "$TMP/input.csv", {
        files: { "input.csv": csv([...monthlyRows("25OCT2026", "1974", "S1", "SNCB/NMBS", night), ...monthlyRows("25OCT2026", "9999", "L 23", "SNCB/NMBS", lateNight)]) },
      }),
      { name: "store", dump: true },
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
        files: { "d1.csv": csv([...d1Rows("1974", "S1", night), ...d1Rows("9999", "L 23", lateNight), "2026-10-25,77,X,SNCB/NMBS,,,,,,,,X: A -> B,NOWHERE STATION,,,,,"], D1_HEADER) },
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
    if (step.stdinFrom) step.stdin = unexpand(outputs.get(step.stdinFrom)!, tmp, store);
    let text: string;
    if (step.dump) text = unexpand(dumpStore(store), tmp, store);
    else {
      const { code, stdout } = await run(step.args!.map((a) => expand(a, tmp, store)), { ...step, stdin: step.stdin && expand(step.stdin, tmp, store) }, tmp, store);
      text = unexpand(stdout, tmp, store);
      outputs.set(step.name, stdout);
      text = `exit ${code}\n${text}`;
    }
    writeFileSync(join(OUT, group.name, `${step.name}.out`), text);
    const { stdinFrom: _, ...resolved } = step;
    steps.push(resolved);
  }
  spec.push({ name: group.name, steps });
  rmSync(tmp, { recursive: true, force: true });
}
writeFileSync(join(OUT, "scenarios.json"), `${JSON.stringify(spec, null, 1)}\n`);
console.log(`wrote ${spec.reduce((n, g) => n + g.steps.length, 0)} scenarios to ${OUT}`);
