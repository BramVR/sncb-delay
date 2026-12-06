import assert from "node:assert/strict";
import { cpSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { before, describe, it } from "node:test";
import { type Deps, runCheck, runClaim, runIngest, runScan } from "../src/cli.ts";
import { CliError } from "../src/errors.ts";
import { day as dayModel } from "../src/history.ts";
import { parsePoints, POINTS_URL, stations } from "../src/infrabel.ts";
import { connectionsUrl } from "../src/irail.ts";
import { defaultStoreDir, readDay, writeDay } from "../src/store.ts";
import { brusselsToEpochSeconds, repeatedHour } from "../src/time.ts";
import { deps, fixtureFetch, infrabelFixture, monthlyRows, tempStore } from "./helpers.ts";

const NOW = Date.parse("2026-12-06T09:00:00+01:00");
const store = tempStore();
const points = readFileSync(infrabelFixture("points.json"), "utf8");

before(async () => {
  for (const month of ["2026-09", "2026-10"]) {
    const d = { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW };
    await runIngest(["--month", month, "--file", infrabelFixture(`monthly-${month.replace("-", "")}.csv`), "--store", store], d);
  }
});

function cached(opts: { irail?: boolean } = {}) {
  return { ...deps(), fetch: fixtureFetch({}, opts), storeDir: store, now: () => NOW };
}

async function check(args: string[], d: Deps = cached()): Promise<any> {
  const result = await runCheck(args, d);
  assert.equal(result.code, 0);
  return result.output;
}

const trip = (date: string) => ["--date", date, "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"];
const legSummary = (legs: any[]) =>
  legs.map((l) => `${l.train} ${l.from.station.name} ${l.from.planned.slice(11, 16)}${fmt(l.from.delay)} -> ${l.to.station.name} ${l.to.planned.slice(11, 16)}${fmt(l.to.delay)}`);
// Infrabel delays are exact (fractional minutes): print them as signed m:ss.
const fmt = (delay: number | null) => {
  if (delay === null) return "?";
  const s = Math.round(delay * 60);
  return `${s < 0 ? "-" : "+"}${Math.floor(Math.abs(s) / 60)}:${String(Math.abs(s) % 60).padStart(2, "0")}`;
};

describe("check on a date with cached Infrabel data", () => {
  it("takes actuals from Infrabel and cites the official record (2026-10-15)", async () => {
    const d = cached();
    const out = await check(trip("2026-10-15"), d);

    assert.equal(out.planned.basis, "irail-timetable");
    assert.deepEqual(legSummary(out.planned.legs), [
      "S32 2567 Puurs 17:06-0:10 -> Antwerpen-Berchem 17:42+7:21",
      "IC 4238 Antwerpen-Berchem 17:52+0:09 -> Turnhout 18:38+0:29",
    ]);
    // At Berchem 17:49:21, IC 4238 left 17:52:09: the 2-minute transfer was made. S32 2567 left Puurs
    // 10 s early, which never strands the traveller on their own first train.
    assert.deepEqual(out.missedConnections, []);
    assert.deepEqual(out.trainsTaken, ["S32 2567", "IC 4238"]);
    assert.equal(out.actualArrival, "2026-10-15T18:38:29+02:00");
    assert.equal(out.delayMinutes, 0);
    assert.deepEqual(out.certainty, { definite: true, reasons: [], nextSteps: [] });
    assert.equal(out.delaySeconds, 29);
    assert.equal(out.actuals.available, true);
    assert.deepEqual(out.actuals.sources, [
      {
        kind: "infrabel",
        dataset: "Data_raw_punctuality_202610.csv",
        date: "2026-10-15",
        url: "https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_202610.csv",
        license: "CC0 1.0",
      },
    ]);
    assert.deepEqual(out.actuals.evidence[0].alighting, {
      station: "Antwerpen-Berchem",
      ptcar: 139,
      planned: "2026-10-15T17:42:00+02:00",
      actual: "2026-10-15T17:49:21+02:00",
      delaySeconds: 441,
    });
    assert.equal(out.actuals.evidence[1].boarding.actual, "2026-10-15T17:52:09+02:00");
    assert.deepEqual(out.attribution.map((a: any) => a.license.slice(0, 9)), ["CC BY 4.0", "CC0 1.0 ("]);
    assert.equal(d.fetch.calls.length, 1, "alternatives come from the cache, not iRail");
  });

  it("finds the fastest catchable alternative among trains that actually ran", async () => {
    const out = await check([...trip("2026-10-15"), "--delay", "S32 2567=15"]);

    assert.deepEqual(
      out.missedConnections.map((m: any) => [m.atStation.name, m.train, m.arrivedAt, m.reason]),
      [["Antwerpen-Berchem", "IC 4238", "2026-10-15T17:57:00+02:00", "missed"]],
    );
    assert.deepEqual(legSummary(out.fastestAlternative.legs), [
      "L 2867 Antwerpen-Berchem 18:04+0:04 -> Lier 18:17-0:23",
      "IC 3416 Lier 18:23+4:21 -> Turnhout 18:53+6:16",
    ]);
    assert.deepEqual(out.fastestAlternative.assumedOnTime, []);
    assert.equal(out.fastestAlternative.legs[0].from.station.id, "ptcar:139");
    assert.equal(out.actualArrival, "2026-10-15T18:59:16+02:00");
    assert.equal(out.delayMinutes, 21);
    assert.deepEqual(out.actuals.evidence.map((e: any) => e.train), ["S32 2567", "L 2867", "IC 3416"]);
    assert.deepEqual(out.actuals.sources.map((s: any) => s.kind), ["infrabel", "manual"]);
  });

  it("marks the official records a manual value replaced and says what manual values cannot change (2026-10-15)", async () => {
    const out = await check([...trip("2026-10-15"), "--delay", "S32 2567=15"]);
    const alighting = out.actuals.evidence[0].alighting;
    assert.equal(alighting.actual, "2026-10-15T17:49:21+02:00");
    assert.equal(alighting.overriddenBy, "manual");
    assert.equal(out.actuals.evidence[0].boarding.overriddenBy, undefined);
    assert.equal(out.actuals.evidence[2].alighting.overriddenBy, undefined);
    assert.ok(out.notes.includes("S32 2567 arrival at Antwerpen-Berchem: manual 15 min late (17:57:00) replaces the official 17:49:21 (--delay/--observed-arrival flags)."));

    const observed = await check([...trip("2026-10-15"), "--observed-arrival", "18:30"]);
    assert.equal(observed.actualArrival, "2026-10-15T18:30:00+02:00");
    assert.equal(observed.actuals.evidence[1].alighting.overriddenBy, "manual");
    assert.ok(observed.notes.includes("Observed arrival 18:30:00 (--delay/--observed-arrival flags) replaces the official 18:38:29 of IC 4238 at Turnhout."));

    assert.ok(out.notes.some((n: string) => n.startsWith("Manual actuals on a cached date only adjust trains the alternative search already found")));

    // A manual --delay makes the computed 18:40 beat the observed 19:30: the note names the computed arrival.
    const both = await check([...trip("2026-10-15"), "--delay", "IC 4238=2", "--observed-arrival", "19:30"]);
    assert.deepEqual([both.actualArrival, both.arrivalBasis], ["2026-10-15T18:40:00+02:00", "min(observed, computed)"]);
    assert.ok(!both.notes.some((n: string) => n.startsWith("Observed arrival 18:40:00")));
    assert.ok(both.notes.includes("Observed arrival 19:30:00 (--delay/--observed-arrival flags) is later than the computed arrival 18:40:00, which is used."));
    assert.ok(both.notes.includes("IC 4238 arrival at Turnhout: manual 2 min late (18:40:00) replaces the official 18:38:29 (--delay/--observed-arrival flags)."));
    const later = await check([...trip("2026-10-15"), "--observed-arrival", "19:30"]);
    assert.equal(later.actuals.evidence[1].alighting.overriddenBy, undefined);
    assert.ok(later.notes.some((n: string) => n.includes("is later than the computed arrival 18:38:29")));

    const plain = await check(trip("2026-10-15"));
    assert.ok(!plain.notes.some((n: string) => n.startsWith("Manual actuals on a cached date")));
    assert.ok(plain.actuals.evidence.every((e: any) => e.boarding?.overriddenBy === undefined && e.alighting?.overriddenBy === undefined));
  });

  it("treats a train that did not stop at the boarding station as canceled (2026-10-06)", async () => {
    const out = await check([...trip("2026-10-06"), "--ticket", "flex"]);

    assert.equal(out.planned.legs[0].from.canceled, true);
    assert.ok(out.notes.some((n: string) => n.includes("S32 2567 not in Infrabel data for 2026-10-06 at Puurs")));
    assert.deepEqual(
      out.missedConnections.map((m: any) => [m.atStation.name, m.train, m.reason]),
      [["Puurs", "S32 2567", "canceled"]],
    );
    // S32 2367 (17:36) and S32 2568 (18:06) both make IC 4239: a traveller at Puurs takes the first.
    assert.deepEqual(legSummary(out.fastestAlternative.legs), [
      "S32 2367 Puurs 17:36-0:01 -> Antwerpen-Berchem 18:12+0:56",
      "IC 4239 Antwerpen-Berchem 18:52+0:16 -> Turnhout 19:38-0:12",
    ]);
    assert.deepEqual(out.trainsTaken, ["S32 2367", "IC 4239"]);
    assert.equal(out.actuals.evidence[1].alighting.actual, "2026-10-06T19:37:48+02:00");
  });

  // Official 19:37:48 against planned 18:38:00 is 59 min 48 s: below "at least 60 minutes".
  it("counts whole minutes down from the official seconds (2026-10-06: 59:48, 2026-10-07: 60:24)", async () => {
    const short = await check([...trip("2026-10-06"), "--ticket", "flex"]);
    assert.equal(short.actualArrival, "2026-10-06T19:37:48+02:00");
    assert.equal(short.delaySeconds, 3588);
    assert.equal(short.delayMinutes, 59);
    assert.equal(short.compensation.tracks[0].reached, false);
    assert.ok(short.notes.some((n: string) => n.includes("Official arrival 19:37:48 against planned 18:38:00: 59 min 48 s late, within 2 minutes of the 60-minute threshold") && n.includes("NMBS's own rounding may differ")));

    const long = await check([...trip("2026-10-07"), "--ticket", "flex"]);
    assert.equal(long.actualArrival, "2026-10-07T19:38:24+02:00");
    assert.equal(long.delaySeconds, 3624);
    assert.equal(long.delayMinutes, 60);
    assert.equal(long.compensation.tracks[0].reached, true);
    assert.ok(long.notes.some((n: string) => n.includes("60 min 24 s late")));
  });

  it("reads the September file too (2026-09-15)", async () => {
    const out = await check(trip("2026-09-15"));
    assert.deepEqual(out.actuals.evidence[1].alighting, {
      station: "Turnhout",
      ptcar: 1161,
      planned: "2026-09-15T18:38:00+02:00",
      actual: "2026-09-15T18:39:31+02:00",
      delaySeconds: 91,
    });
    assert.equal(out.actualArrival, "2026-09-15T18:39:31+02:00");
    assert.equal(out.delayMinutes, 1);
    assert.equal(out.delaySeconds, 91);
    assert.ok(!out.notes.some((n: string) => n.includes("threshold")));
  });

  it("derives the planned itinerary from Infrabel when iRail fails", async () => {
    const out = await check(trip("2026-10-15"), cached({ irail: false }));

    assert.equal(out.planned.basis, "infrabel-planned");
    assert.ok(out.notes.some((n: string) => n.includes("derived from Infrabel planned times because iRail failed")));
    assert.deepEqual(legSummary(out.planned.legs), [
      "S32 2567 Puurs 17:06-0:10 -> Antwerpen-Berchem 17:42+7:21",
      "IC 4238 Antwerpen-Berchem 17:52+0:09 -> Turnhout 18:38+0:29",
    ]);
    assert.equal(out.delayMinutes, 0);
    assert.ok(out.notes.some((n: string) => n.includes("The planned and actual arrivals and the delay above are not proof")));
    assert.deepEqual(out.attribution.map((a: any) => a.license.slice(0, 7)), ["CC0 1.0"]);
  });

  // S32 2567 skipped Puurs on 2026-10-07, so Infrabel has no 17:06 departure there: without the
  // iRail timetable, a canceled train cannot be told from one that never ran.
  it("reports an unknown itinerary, not no departure, when iRail fails and Infrabel has none (2026-10-07)", async () => {
    await assert.rejects(runCheck(trip("2026-10-07"), cached({ irail: false })), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "itinerary_unknown");
      assert.equal(err.exitCode, 1);
      assert.match(err.message, /canceled that day is absent from Infrabel data/);
      assert.ok((err.details!.nextSteps as string[]).some((s) => s.includes("Rerun when iRail is reachable")));
      return true;
    });
    // The iRail timetable answers for Saturday 2026-10-10 and has no 17:06: that is no departure.
    await assert.rejects(runCheck(trip("2026-10-10"), cached()), (err: unknown) => err instanceof CliError && err.code === "no_matching_departure");

    const result = await runScan(["--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-10-07", "--until", "2026-10-07"], cached({ irail: false }));
    const day = (result.output as any).days[0];
    assert.equal(day.status, "unknown");
    assert.match(day.nextStep, /Rerun when iRail is reachable/);
  });

  it("resolves station names exactly, never to lookalikes", async () => {
    const out = await check(["--date", "2026-10-15", "--from", "antwerpen-berchem", "--to", "LIER", "--dep", "18:04"], cached({ irail: false }));
    assert.deepEqual(legSummary(out.planned.legs), ["L 2867 Antwerpen-Berchem 18:04+0:04 -> Lier 18:17-0:23"]);
    assert.deepEqual([out.planned.legs[0].from.station.id, out.planned.legs[0].to.station.id], ["ptcar:139", "ptcar:732"]);

    const turnhout = await check(["--date", "2026-10-15", "--from", "Anvers-Berchem", "--to", "Turnhout", "--dep", "17:52"], cached({ irail: false }));
    assert.equal(turnhout.planned.legs.at(-1).to.station.id, "ptcar:1161");

    await assert.rejects(runCheck(["--date", "2026-10-15", "--from", "Berchem", "--to", "Lier", "--dep", "18:04"], cached({ irail: false })), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "unknown_station");
      const names = (err.details!.candidates as any[]).map((c) => c.name);
      assert.ok(names.includes("Antwerpen-Berchem") && names.includes("Sint-Agatha-Berchem"));
      return true;
    });
  });
});

describe("a traveller whose own train leaves seconds early", () => {
  // Real 2026-09-16 (fixture rows): IC 3035 left Veurne 13:00:55, 5 s early, and sat at Antwerpen-Zuid
  // from 15:06:18 to 16:27:17, reaching Antwerpen-Berchem 16:32:07 (85 min late). S32 2364 left
  // Antwerpen-Zuid 15:49:56 and reached Antwerpen-Berchem 15:53:38: changing there is the true best.
  const at = (hhmm: string) => Date.parse(`2026-09-16T${hhmm}:00+02:00`);
  const end = (station: string, id: string, hhmm: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(at(hhmm) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.IC3035",
    vehicleinfo: { shortname: "IC 3035" },
  });
  const timetable = { departure: end("Veurne", "BE.NMBS.008892338", "13:01"), arrival: end("Antwerpen-Berchem", "BE.NMBS.008821121", "15:07") };
  const served = { [connectionsUrl("Veurne", "Antwerpen-Berchem", at("13:01"))]: { status: 200, body: JSON.stringify({ connection: [timetable] }) } };

  it("still reroutes from the train they boarded (2026-09-16 Veurne -> Antwerpen-Berchem 13:01)", async () => {
    const out = await check(["--date", "2026-09-16", "--from", "Veurne", "--to", "Antwerpen-Berchem", "--dep", "13:01"], { ...cached(), fetch: fixtureFetch(served, { irail: false }) });
    assert.equal(out.planned.basis, "irail-timetable");
    assert.deepEqual(out.trainsTaken, ["IC 3035", "S32 2364"]);
    assert.deepEqual(legSummary(out.fastestAlternative.legs), [
      "IC 3035 Veurne 13:01-0:05 -> Antwerpen-Zuid 15:01+5:18",
      "S32 2364 Antwerpen-Zuid 15:07+42:56 -> Antwerpen-Berchem 15:12+41:38",
    ]);
    assert.deepEqual(out.fastestAlternative.assumedOnTime, []);
    assert.equal(out.actualArrival, "2026-09-16T15:53:38+02:00");
    assert.deepEqual([out.delayMinutes, out.delaySeconds], [46, 2798]);
  });
});

describe("an itinerary derived from Infrabel data", () => {
  // Synthetic Antwerpen-Berchem -> Lier 10:00: IC 9201 arrives 65 min late on 2026-12-03 and 35 min late
  // on 2026-12-04, with no other train. On 2026-12-02 two trains leave at 10:00: IC 9201 (planned 10:15,
  // arrives 11:20) and L 9203 (planned 10:40, arrives 11:25). Without the timetable the derived plan is
  // IC 9201, 65 min late; if the traveller's timetable train was L 9203, the same ride is 40 min late.
  const store = tempStore();
  const header = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8").split("\n")[0];
  const run = (date: string, train: string, relation: string, planned: string, arrival: string) =>
    monthlyRows(date, train, relation, "SNCB/NMBS", [
      { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, "10:00:00"], real: [null, "10:00:00"] },
      { ptcar: 732, name: "LIER", planned: [planned, null], real: [arrival, null] },
    ]);
  const file = join(store, "dec.csv");
  const rows = [
    ...run("03DEC2026", "9201", "IC 30", "10:15:00", "11:20:00"),
    ...run("04DEC2026", "9201", "IC 30", "10:15:00", "10:50:00"),
    ...run("02DEC2026", "9201", "IC 30", "10:15:00", "11:20:00"),
    ...run("02DEC2026", "9203", "L 23", "10:40:00", "11:25:00"),
  ];
  writeFileSync(file, `${[header, ...rows].join("\n")}\n`);
  const route = ["--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--store", store];

  // The timetable for 2026-12-02 as iRail would give it: the traveller's train is L 9203.
  const at = (hhmm: string) => Date.parse(`2026-12-02T${hhmm}:00+01:00`);
  const end = (station: string, id: string, hhmm: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(at(hhmm) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.L9203",
    vehicleinfo: { shortname: "L 9203" },
  });
  const timetable = { departure: end("Antwerpen-Berchem", "BE.NMBS.008821121", "10:00"), arrival: end("Lier", "BE.NMBS.008821311", "10:40") };
  const served = { [connectionsUrl("Antwerpen-Berchem", "Lier", at("10:00"))]: { status: 200, body: JSON.stringify({ connection: [timetable] }) } };

  before(async () => {
    await runIngest(["--month", "2026-12", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
  });

  it("never counts a delay on it as proof, 60+ included", async () => {
    const long = await check(["--date", "2026-12-03", ...route], cached({ irail: false }));
    assert.deepEqual([long.planned.basis, long.delayMinutes, long.certainty.definite], ["infrabel-planned", 65, false]);
    assert.ok(long.notes.some((n: string) => n.includes("are not proof, neither as a delay nor as a lower bound")));
    assert.ok(!long.notes.some((n: string) => /lower bound on the real delay/.test(n)));

    const short = await check(["--date", "2026-12-04", ...route], cached({ irail: false }));
    assert.equal(short.delayMinutes, 35);
    assert.ok(short.notes.some((n: string) => n.includes("not proof")));

    const scanned: any = (await runScan([...route, "--since", "2026-12-03", "--until", "2026-12-04"], cached({ irail: false }))).output;
    assert.deepEqual(scanned.days.map((d: any) => [d.date, d.status, d.delayMinutes ?? null]), [["2026-12-03", "unknown", null], ["2026-12-04", "unknown", null]]);
    assert.match(scanned.days[0].reason, /iRail timetable unavailable.*measured 65 min against it, not proof/);
    assert.match(scanned.days[0].nextStep, /iRail timetable has this departure.*delay-certificate/);
    assert.deepEqual([scanned.claims, scanned.summary.delayed60], [[], 0]);
  });

  it("can pick another first train than the timetable, so 60+ is not even a lower bound (2026-12-02)", async () => {
    const derived = await check(["--date", "2026-12-02", ...route], cached({ irail: false }));
    assert.deepEqual([derived.planned.basis, derived.trainsTaken, derived.delayMinutes], ["infrabel-planned", ["IC 9201"], 65]);

    const timetable = await check(["--date", "2026-12-02", ...route], { ...cached(), fetch: fixtureFetch(served, { irail: false }) });
    assert.deepEqual([timetable.planned.basis, timetable.planned.legs[0].train, timetable.trainsTaken, timetable.delayMinutes], ["irail-timetable", "L 9203", ["IC 9201"], 40]);

    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(derived) }), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "claim_not_eligible");
      assert.match(err.message, /not definite: iRail timetable unavailable for this departure: the itinerary was derived from Infrabel data.*not proof\); pass --force/);
      return true;
    });
    const forced: any = (await runClaim(["--force"], { readInput: async () => JSON.stringify(derived) })).output;
    assert.match(forced.warning, /^forced: the result is not definite: iRail timetable unavailable/);
    assert.equal(forced.form.delayMinutes, 65);
  });
});

describe("a planned itinerary derived from Infrabel times by wall-clock minute", () => {
  // Synthetic. 2026-10-20: L 9301 leaves Antwerpen-Berchem at 20:22:54 (Infrabel planned times carry
  // seconds). 2026-10-25, the autumn change: S 9401 leaves Antwerpen-Berchem at 02:03 in the first
  // instance of the repeated hour and reaches Lier 02:15+02:00; S 9403 comes from Puurs 02:50, so its
  // 02:03 at Antwerpen-Berchem is the second instance, reaching Lier 02:12+01:00, 57 minutes later.
  const store = tempStore();
  const header = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8").split("\n")[0];
  const at = (ptcar: number, name: string, arr: string | null, dep: string | null) => ({ ptcar, name, planned: [arr, dep] as [string | null, string | null], real: [arr, dep] as [string | null, string | null] });
  const rows = [
    ...monthlyRows("20OCT2026", "9301", "L 23", "SNCB/NMBS", [at(139, "ANTWERPEN-BERCHEM", null, "20:22:54"), at(732, "LIER", "20:40:10", null)]),
    ...monthlyRows("25OCT2026", "9401", "S 1", "SNCB/NMBS", [at(139, "ANTWERPEN-BERCHEM", null, "02:03:00"), at(732, "LIER", "02:15:00", null)]),
    ...monthlyRows("25OCT2026", "9403", "S 1", "SNCB/NMBS", [at(977, "PUURS", null, "02:50:00"), at(139, "ANTWERPEN-BERCHEM", "02:03:00", "02:03:00"), at(732, "LIER", "02:12:00", null)]),
  ];
  const file = join(store, "oct.csv");
  writeFileSync(file, `${[header, ...rows].join("\n")}\n`);
  const route = (date: string, dep: string) => ["--date", date, "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", dep, "--store", store];

  before(async () => {
    await runIngest(["--month", "2026-10", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
  });

  it("finds a departure whose planned time has seconds (2026-10-20 20:22:54 for --dep 20:22)", async () => {
    const out = await check(route("2026-10-20", "20:22"), cached({ irail: false }));
    assert.equal(out.planned.basis, "infrabel-planned");
    assert.deepEqual(legSummary(out.planned.legs), ["L 9301 Antwerpen-Berchem 20:22+0:00 -> Lier 20:40+0:00"]);
    assert.equal(out.planned.departure, "2026-10-20T20:22:54+02:00");
  });

  it("reports both instances of a repeated wall minute as ambiguous, never picking one (2026-10-25 02:03)", async () => {
    await assert.rejects(runCheck(route("2026-10-25", "02:03"), cached({ irail: false })), (err) => {
      assert.ok(err instanceof CliError);
      assert.deepEqual([err.code, err.exitCode], ["ambiguous_departure", 2]);
      assert.deepEqual(
        (err.details!.departures as any[]).map((d) => [d.departure, d.utcOffset, d.trains]),
        [["2026-10-25T02:03:00+02:00", "+02:00", ["S 9401"]], ["2026-10-25T02:03:00+01:00", "+01:00", ["S 9403"]]],
      );
      return true;
    });
    const [day] = ((await runScan([...route("2026-10-25", "02:03").slice(2), "--since", "2026-10-25", "--until", "2026-10-25"], cached({ irail: false }))).output as any).days;
    assert.deepEqual([day.status, day.nextStep], ["unknown", "Get the delay certificate for the train you took (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back)."]);
    assert.match(day.reason, /repeated by the autumn clock change.*02:03:00\+02:00 \(S 9401\) and 02:03:00\+01:00 \(S 9403\)/);
  });
});

// Real 2026-09-04 (fixture rows): L 4881 was due to leave Antoing at 09:33 (Blaton 09:46) and left at
// 11:17:03; L 4882 left at 10:33:24 and reached Blaton at 10:46:14. The traveller was at Antoing from
// 09:33, so an observed arrival before L 4881's actual departure is the train they took instead. The
// iRail timetable answer is synthetic (planned times only); station ids resolve to PTCARs by name.
describe("observed arrival on a later train than the selected one (2026-09-04 Antoing -> Blaton 09:33)", () => {
  const at = (hhmm: string) => Date.parse(`2026-09-04T${hhmm}:00+02:00`);
  const end = (station: string, id: string, hhmm: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(at(hhmm) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.L4881",
    vehicleinfo: { shortname: "L 4881" },
  });
  const timetable = { departure: end("Antoing", "BE.NMBS.008885704", "09:33"), arrival: end("Blaton", "BE.NMBS.008885001", "09:46") };
  const served = { [connectionsUrl("Antoing", "Blaton", at("09:33"))]: { status: 200, body: JSON.stringify({ connection: [timetable] }) } };
  const d = () => ({ ...cached(), fetch: fixtureFetch(served, { irail: false }) });
  const trip = ["--date", "2026-09-04", "--from", "Antoing", "--to", "Blaton", "--dep", "09:33", "--ticket", "flex"];
  const claimOf = async (out: any) => ((await runClaim([], { readInput: async () => JSON.stringify(out) })).output as any).form;

  it("claims 60 min on L 4882 without an observation", async () => {
    const out = await check(trip, d());
    assert.equal(out.planned.basis, "irail-timetable");
    assert.deepEqual([out.trainsTaken, out.actualArrival, out.delayMinutes, out.certainty.definite], [["L 4882"], "2026-09-04T10:46:14+02:00", 60, true]);
    assert.equal((await claimOf(out)).delayMinutes, 60);
  });

  // 10:46 names an instant in [10:46:00, 10:47:00): L 4882's 10:46:14 explains it; L 4881, still at Antoing, cannot.
  it("accepts --observed-arrival 10:46, before L 4881 left, and claims 60 min on L 4882", async () => {
    const out = await check([...trip, "--observed-arrival", "10:46"], d());
    assert.deepEqual([out.trainsTaken, out.actualArrival, out.arrivalBasis, out.delayMinutes, out.certainty.definite], [["L 4882"], "2026-09-04T10:46:00+02:00", "min(observed, computed)", 60, true]);
    const form = await claimOf(out);
    assert.deepEqual([form.trainsTaken, form.delayMinutes], [["L 4882"], 60]);
  });

  it("does not take L 4882 for --observed-arrival 10:45, the minute before it arrived", async () => {
    const out = await check([...trip, "--observed-arrival", "10:45"], d());
    assert.deepEqual([out.trainsTaken, out.actualArrival, out.delayMinutes], [["L 4881"], "2026-09-04T10:45:00+02:00", 59]);
  });
});

describe("several trains in one wall-clock minute at one UTC offset", () => {
  // Real 2026-09-09: IC 2810 leaves Gent-Sint-Pieters at 11:41:00 (Brussel-Noord 12:22), IC 2309 at
  // 11:41:24 (Brussel-Noord 12:32). Two trains in a minute are not two instants of the same minute.
  it("takes the earliest planned arrival from the Infrabel plan, not ambiguous_departure", async () => {
    const out = await check(["--date", "2026-09-09", "--from", "Gent-Sint-Pieters", "--to", "Brussel-Noord", "--dep", "11:41"], cached({ irail: false }));
    assert.equal(out.planned.basis, "infrabel-planned");
    assert.deepEqual(legSummary(out.planned.legs), ["IC 2810 Gent-Sint-Pieters 11:41+4:34 -> Brussel-Noord 12:22+2:29"]);
    assert.equal(out.certainty.definite, false);
  });

  it("takes the earliest planned arrival from the iRail timetable, in either response order", async () => {
    const end = (station: string, iso: string, train: string) => ({
      station,
      stationinfo: { id: `test:${station}`, name: station },
      time: String(Date.parse(iso) / 1000),
      delay: "0",
      canceled: "0",
      vehicle: `BE.NMBS.${train.replace(" ", "")}`,
      vehicleinfo: { shortname: train },
    });
    const run = (train: string, arrives: string) => ({
      departure: end("Gent-Sint-Pieters", "2026-09-09T11:41:00+02:00", train),
      arrival: end("Brussel-Noord", arrives, train),
    });
    const ic2810 = run("IC 2810", "2026-09-09T12:22:00+02:00");
    const ic2309 = run("IC 2309", "2026-09-09T12:32:00+02:00");
    const url = connectionsUrl("Gent-Sint-Pieters", "Brussel-Noord", Date.parse("2026-09-09T11:41:00+02:00"));
    for (const connection of [[ic2810, ic2309], [ic2309, ic2810]]) {
      const d = { ...cached(), fetch: fixtureFetch({ [url]: { status: 200, body: JSON.stringify({ connection }) } }, { irail: false }) };
      const out = await check(["--date", "2026-09-09", "--from", "Gent-Sint-Pieters", "--to", "Brussel-Noord", "--dep", "11:41"], d);
      assert.equal(out.planned.basis, "irail-timetable");
      assert.deepEqual(legSummary(out.planned.legs), ["IC 2810 Gent-Sint-Pieters 11:41+4:34 -> Brussel-Noord 12:22+2:29"], connection[0]!.departure.vehicleinfo.shortname);
    }
  });
});

describe("official times in the repeated autumn hour (real S1 1974, 2026-10-25)", () => {
  // S1 1974 runs into the night of the change. Its 02:xx actuals cannot be placed: route order puts
  // Hove 02:55:43 in the first instance and Antwerpen-Centraal 02:09:26 in the second (a 67:26 delay),
  // while Infrabel's own DELAY_ARR there says 446 s. Neither is proof.
  const end = (station: string, iso: string) => ({
    station,
    stationinfo: { id: `test:${station}`, name: station },
    time: String(Date.parse(iso) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.S11974",
    vehicleinfo: { shortname: "S1 1974" },
  });
  const timetable = { connection: [{ departure: end("Hove", "2026-10-25T01:47:00+02:00"), arrival: end("Antwerpen-Centraal", "2026-10-25T02:02:00+02:00") }] };
  const url = connectionsUrl("Hove", "Antwerpen-Centraal", Date.parse("2026-10-25T01:47:00+02:00"));
  const replay = (storeDir = store) => ({ ...cached(), storeDir, fetch: fixtureFetch({ [url]: { status: 200, body: JSON.stringify(timetable) } }, { irail: false }) });
  const route = ["--from", "Hove", "--to", "Antwerpen-Centraal", "--dep", "01:47"];

  it("is never a definite delay: check, scan and claim", async () => {
    const out = await check(["--date", "2026-10-25", ...route], replay());
    assert.equal(out.planned.basis, "irail-timetable");
    assert.deepEqual([out.actualArrival, out.delayMinutes], [null, null]);
    assert.ok(out.notes.includes("Actual arrival delay unknown for: S1 1974."));
    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(out) }), (err) => err instanceof CliError && err.code === "claim_not_eligible");

    const scanned = (await runScan([...route, "--since", "2026-10-25", "--until", "2026-10-25"], replay())).output as any;
    assert.deepEqual([scanned.days[0].status, scanned.claims], ["unknown", []]);
  });

  // A store ingested before the store read actual times in that hour as missing kept them, placed by
  // route order: Hove 02:55:43 in the first instance, Mortsel 02:02:17 onwards in the second. It must
  // read the same as a fresh one, without a re-ingest.
  it("reads the same from a day file that kept those actual times", async () => {
    const old = tempStore();
    cpSync(store, old, { recursive: true });
    const real = new Map(
      readFileSync(infrabelFixture("monthly-202610.csv"), "utf8")
        .split("\n")
        .filter((l) => l.startsWith("25OCT2026,1,1974,"))
        .map((l) => l.split(","))
        .map((c) => [Number(c[7]), [c[11], c[13]].map((t) => (t ? brusselsToEpochSeconds("2026-10-25", t!) : null))] as const),
    );
    let last = -Infinity;
    const routeOrder = (t: number | null) => {
      if (t === null) return null;
      if (repeatedHour(t) && t < last) t += 3600;
      return (last = t);
    };
    const day = (await readDay(store, "2026-10-25"))!;
    const s1 = day.trains.find((t) => t.number === "1974")!;
    const stops = s1.stops.map((s) => ({ ...s, actualArr: routeOrder(real.get(s.ptcar)![0]!), actualDep: routeOrder(real.get(s.ptcar)![1]!) }));
    // Entirely outside 02:00-02:59: 01:31 summer time and 03:59 winter time.
    const outside = { number: "9998", relation: "L 23", operator: "SNCB/NMBS", stops: [
      { ptcar: 139, plannedArr: null, plannedDep: Date.parse("2026-10-25T01:30:00+02:00") / 1000, actualArr: null, actualDep: Date.parse("2026-10-25T01:31:10+02:00") / 1000 },
      { ptcar: 732, plannedArr: Date.parse("2026-10-25T03:58:00+01:00") / 1000, plannedDep: null, actualArr: Date.parse("2026-10-25T03:59:50+01:00") / 1000, actualDep: null },
    ] };
    await writeDay(old, { ...day, trains: [...day.trains.filter((t) => t !== s1), { ...s1, stops }, outside] });
    const raw = JSON.parse(gunzipSync(readFileSync(join(old, "days", "2026-10-25.json.gz"))).toString("utf8"));
    const rawStops = raw.trains.find((t: any) => t[0] === "1974")[3];
    assert.equal(rawStops.at(-1)[3], Date.parse("2026-10-25T02:09:26+01:00") / 1000, "the old file keeps Antwerpen-Centraal 02:09:26 in the second instance");

    const read = (await readDay(old, "2026-10-25"))!;
    const iso = (t: number | null) => t && new Date(t * 1000).toISOString();
    const readS1 = read.trains.find((t) => t.number === "1974")!.stops;
    const twoOClock = Date.parse("2026-10-25T02:00:00+02:00") / 1000;
    for (const [i, s] of readS1.entries()) {
      const kept = (t: number | null) => (t !== null && t < twoOClock ? t : null);
      assert.deepEqual([s.actualArr, s.actualDep], [kept(stops[i]!.actualArr), kept(stops[i]!.actualDep)], `S1 1974 at ${s.ptcar}`);
    }
    assert.deepEqual(readS1.map((s) => iso(s.actualDep))[0], "2026-10-24T23:13:07.000Z", "Nivelles 01:13:07, before the hour, is kept");
    assert.deepEqual(read.trains.find((t) => t.number === "9998"), outside);

    const out = await check(["--date", "2026-10-25", ...route], replay(old));
    assert.deepEqual([out.actualArrival, out.delayMinutes], [null, null]);
    assert.ok(out.notes.includes("Actual arrival delay unknown for: S1 1974."));
    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(out) }), (err) => err instanceof CliError && err.code === "claim_not_eligible");
    const scanned = (await runScan([...route, "--since", "2026-10-25", "--until", "2026-10-25"], replay(old))).output as any;
    assert.deepEqual([scanned.days[0].status, scanned.claims], ["unknown", []]);
  });
});

describe("a check saved by 917f250 on the autumn change, outside the repeated hour", () => {
  // Synthetic 2026-10-25 Antwerpen-Berchem -> Lier. S1 9501 comes from Puurs (01:52+02:00, before the
  // hour), leaves Berchem seconds early in the second instance (02:59:50+01:00) and reaches Lier 90 min
  // late. 917f250's store placed 02:59:50 by route order in the first instance, an hour early, so its
  // check had the traveller on the platform from 01:59:50+02:00 and onto S 9503, 60 min late, and said
  // definite. A fresh check reads 02:59:50 as missing: 90 min, not definite. Each fixture is that
  // check's output on these rows; in the second no saved time falls in the repeated hour at all.
  const header = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8").split("\n")[0];
  type Times = [string | null, string | null];
  const at = (ptcar: number, name: string, planned: Times, real: Times) => ({ ptcar, name, planned, real });
  const s9503 = (dep: string, realDep: string, realArr: string) => [at(139, "ANTWERPEN-BERCHEM", [null, dep], [null, realDep]), at(732, "LIER", ["03:40:00", null], [realArr, null])];
  const scenarios = [
    { fixture: "check-917f250-autumn-boarded-early.json", dep: "03:00", arr: "03:30", real: "05:00", s9503: s9503("02:25:00", "02:30:00", "04:30:00") },
    { fixture: "check-917f250-autumn-left-early.json", dep: "03:02", arr: "03:32", real: "05:02", s9503: s9503("03:01:00", "03:01:00", "04:32:00") },
  ];

  for (const { fixture, dep, arr, real, s9503 } of scenarios) {
    it(`refuses the saved 60-min claim, where a fresh check reads 90 min, not definite (--dep ${dep})`, async () => {
      const saved = readFileSync(new URL(`./fixtures/${fixture}`, import.meta.url), "utf8");
      const doc = JSON.parse(saved);
      assert.deepEqual([doc.rulesVersion, doc.planned.departure, doc.trainsTaken, doc.delayMinutes, doc.certainty.definite], [undefined, `2026-10-25T${dep}:00+01:00`, ["S 9503"], 60, true]);
      await assert.rejects(runClaim([], { readInput: async () => saved }), (err) => {
        assert.ok(err instanceof CliError);
        assert.deepEqual([err.code, err.exitCode], ["claim_not_eligible", 3]);
        assert.match(err.message, /not definite: .*computed before the clock-change fix; rerun check/);
        return true;
      });

      const store = tempStore();
      const s9501 = [
        at(977, "PUURS", [null, "01:50:00"], [null, "01:52:00"]),
        at(139, "ANTWERPEN-BERCHEM", [`${dep}:00`, `${dep}:00`], ["02:59:50", "02:59:50"]),
        at(732, "LIER", [`${arr}:00`, null], [`${real}:00`, null]),
      ];
      const file = join(store, "oct.csv");
      writeFileSync(file, `${[header, ...monthlyRows("25OCT2026", "9501", "S 1", "SNCB/NMBS", s9501), ...monthlyRows("25OCT2026", "9503", "S 1", "SNCB/NMBS", s9503)].join("\n")}\n`);
      await runIngest(["--month", "2026-10", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
      const end = (station: string, iso: string) => ({ station, stationinfo: { id: `test:${station}`, name: station }, time: String(Date.parse(iso) / 1000), delay: "0", canceled: "0", vehicle: "BE.NMBS.S19501", vehicleinfo: { shortname: "S1 9501" } });
      const timetable = { connection: [{ departure: end("Antwerpen-Berchem", `2026-10-25T${dep}:00+01:00`), arrival: end("Lier", `2026-10-25T${arr}:00+01:00`) }] };
      const url = connectionsUrl("Antwerpen-Berchem", "Lier", Date.parse(`2026-10-25T${dep}:00+01:00`));
      const fresh = await check(["--date", "2026-10-25", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", dep, "--ticket", "flex", "--store", store], { ...cached(), fetch: fixtureFetch({ [url]: { status: 200, body: JSON.stringify(timetable) } }, { irail: false }) });
      assert.deepEqual([fresh.trainsTaken, fresh.delayMinutes, fresh.certainty.definite], [["S1 9501"], 90, false]);
    });
  }
});

describe("an iRail departure in the repeated autumn hour", () => {
  // Synthetic iRail responses for 2026-10-25 Brussel-Noord -> Brussel-Centraal 02:03 (no Infrabel day
  // cached): S1 1996 leaves 02:03+02:00, S1 1998 leaves 02:03+01:00, an hour later.
  const NOORD = "BE.NMBS.008812005";
  const CENTRAAL = "BE.NMBS.008813003";
  const end = (station: string, id: string, epochS: number, train: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(epochS),
    delay: "0",
    canceled: "0",
    vehicle: `BE.NMBS.${train.replace(" ", "")}`,
    vehicleinfo: { shortname: train },
  });
  const trip = (dep: string, arr: string, train: string) => ({
    departure: end("Brussel-Noord", NOORD, Date.parse(dep) / 1000, train),
    arrival: end("Brussel-Centraal", CENTRAAL, Date.parse(arr) / 1000, train),
  });
  const first = trip("2026-10-25T02:03:00+02:00", "2026-10-25T02:07:00+02:00", "S1 1996");
  const second = trip("2026-10-25T02:03:00+01:00", "2026-10-25T02:07:00+01:00", "S1 1998");
  const url = connectionsUrl("Brussel-Noord", "Brussel-Centraal", Date.parse("2026-10-25T02:03:00+01:00"));
  const d = (...connection: unknown[]) => ({ ...deps(), fetch: fixtureFetch({ [url]: { status: 200, body: JSON.stringify({ connection }) } }, { irail: false }), now: () => NOW });
  const route = ["--from", "Brussel-Noord", "--to", "Brussel-Centraal", "--dep", "02:03"];

  it("is ambiguous in either response order, and scan reports the date unknown", async () => {
    for (const order of [[first, second], [second, first]]) {
      await assert.rejects(runCheck(["--date", "2026-10-25", ...route], d(...order)), (err) => {
        assert.ok(err instanceof CliError);
        assert.deepEqual([err.code, err.exitCode], ["ambiguous_departure", 2]);
        assert.deepEqual(
          (err.details!.departures as any[]).map((x) => [x.departure, x.utcOffset, x.trains]),
          [["2026-10-25T02:03:00+02:00", "+02:00", ["S1 1996"]], ["2026-10-25T02:03:00+01:00", "+01:00", ["S1 1998"]]],
        );
        return true;
      });
      const [day] = ((await runScan([...route, "--since", "2026-10-25", "--until", "2026-10-25"], d(...order))).output as any).days;
      assert.equal(day.status, "unknown");
      assert.match(day.reason, /02:03:00\+02:00 \(S1 1996\) and 02:03:00\+01:00 \(S1 1998\)/);
    }
  });

  it("is not ambiguous when the matches leave in the same minute at one offset, and takes the earliest planned arrival", async () => {
    const earlier = trip("2026-10-25T02:03:30+02:00", "2026-10-25T02:06:00+02:00", "S1 1990");
    for (const order of [[first, earlier], [earlier, first]]) {
      const out = await check(["--date", "2026-10-25", ...route], d(...order));
      assert.deepEqual(out.planned.legs.map((l: any) => l.train), ["S1 1990"]);
    }
  });

  it("is not ambiguous when the matches leave at the same instant", async () => {
    const out = await check(["--date", "2026-10-25", ...route], d(first, trip("2026-10-25T02:03:00+02:00", "2026-10-25T02:09:00+02:00", "S1 1990")));
    assert.deepEqual(out.planned.legs.map((l: any) => l.train), ["S1 1996"]);
  });
});

describe("ticket validity on cached alternatives", () => {
  // Synthetic 2026-12-01 at Antwerpen-Berchem (139) -> Lier (732): the traveller's IC runs 65 min late;
  // a Eurostar would get them there at 10:20, the next domestic train at 10:45.
  const store = tempStore();
  const header = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8").split("\n")[0];
  const leg = (dep: [string, string], arr: [string, string]) => [
    { ptcar: 139, name: "ANTWERPEN-BERCHEM", planned: [null, dep[0]] as [null, string], real: [null, dep[1]] as [null, string] },
    { ptcar: 732, name: "LIER", planned: [arr[0], null] as [string, null], real: [arr[1], null] as [string, null] },
  ];
  const rows = [
    ...monthlyRows("01DEC2026", "9001", "IC 30", "SNCB/NMBS", leg(["10:00:00", "10:50:00"], ["10:15:00", "11:20:00"])),
    ...monthlyRows("01DEC2026", "9435", "EURST", "THI-FACT", leg(["10:05:00", "10:05:00"], ["10:20:00", "10:20:00"])),
    ...monthlyRows("01DEC2026", "9500", "TGV", "SNCB/NMBS", leg(["10:06:00", "10:06:00"], ["10:21:00", "10:21:00"])),
    ...monthlyRows("01DEC2026", "9002", "L 23", "SNCB/NMBS", leg(["10:30:00", "10:30:00"], ["10:45:00", "10:45:00"])),
    // 2026-12-02: the same late IC, and an ICE that would get the traveller there 10 min late.
    ...monthlyRows("02DEC2026", "9001", "IC 30", "SNCB/NMBS", leg(["10:00:00", "10:50:00"], ["10:15:00", "11:20:00"])),
    ...monthlyRows("02DEC2026", "9600", "ICE", "SNCB/NMBS", leg(["10:05:00", "10:05:00"], ["10:25:00", "10:25:00"])),
  ];
  const file = join(store, "dec.csv");
  writeFileSync(file, `${[header, ...rows].join("\n")}\n`);
  const args = ["--date", "2026-12-01", "--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--store", store];

  before(async () => {
    await runIngest(["--month", "2026-12", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
  });

  it("never takes a Eurostar or TGV as an alternative on a domestic ticket", async () => {
    const stored = (await readDay(store, "2026-12-01"))!;
    assert.deepEqual(stored.trains.map((t) => [t.number, t.operator]), [["9001", "SNCB/NMBS"], ["9002", "SNCB/NMBS"], ["9435", "THI-FACT"], ["9500", "SNCB/NMBS"]]);

    const out = await check(args, cached({ irail: false }));
    assert.deepEqual(out.trainsTaken, ["L 9002"]);
    assert.equal(out.actualArrival, "2026-12-01T10:45:00+01:00");
    assert.equal(out.delayMinutes, 30);
  });

  it("never takes an ICE as an alternative on a domestic ticket (2026-12-02: 65 min stays 65, not 10)", async () => {
    const out = await check([...args.slice(0, 1), "2026-12-02", ...args.slice(2)], cached({ irail: false }));
    assert.deepEqual([out.trainsTaken, out.delayMinutes, out.fastestAlternative, out.fasterIfOnTime], [["IC 9001"], 65, null, null]);
  });

  it("still reads an ineligible train's actuals when it is the itinerary's own train", async () => {
    const day = dayModel((await readDay(store, "2026-12-01"))!, stations(parsePoints(JSON.parse(points))));
    const ref = (ptcar: number) => day.ref(ptcar);
    const { journey } = day.overlay({
      legs: [{ train: "EURST 9435", vehicleId: "x", from: { station: ref(139), planned: "2026-12-01T10:05:00+01:00", delay: null, canceled: false }, to: { station: ref(732), planned: "2026-12-01T10:20:00+01:00", delay: null, canceled: false } }],
    });
    assert.deepEqual([journey.legs[0]!.from.delay, journey.legs[0]!.to.delay, journey.legs[0]!.to.canceled], [0, 0, false]);
  });

  it("asks for a re-ingest instead of misreading a day file from an older version", async () => {
    const old = tempStore();
    mkdirSync(join(old, "days"));
    writeFileSync(join(old, "points.json"), readFileSync(join(store, "points.json")));
    const doc = { schema: "sncb-delay/day@1", date: "2026-10-15", dataset: "Data_raw_punctuality_202610.csv", url: "u", license: "CC0 1.0", ingestedAt: "t", trains: [["4238", "IC 30", [[139, 1, 1, 1, 1]]]] };
    writeFileSync(join(old, "days", "2026-10-15.json.gz"), gzipSync(JSON.stringify(doc)));
    await assert.rejects(runCheck([...trip("2026-10-15"), "--store", old], cached()), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "store_error");
      assert.match(err.message, /older sncb-delay \(sncb-delay\/day@1, need sncb-delay\/day@2\); rerun `sncb-delay ingest --month 2026-10`/);
      return true;
    });
  });
});

describe("a cached stop with a planned time and no official one", () => {
  // Synthetic Antwerpen-Berchem (139) -> Lier (732) 10:00, timetable train IC 9001 (planned 10:15), which
  // arrives 11:20, 65 min late. Each date adds one route through a stop missing its official time:
  // 2026-12-01 (the reviewer's IC 9002): IC 9002 leaves 10:05 and reaches Lier 10:50, verified (35 min
  //   late), but its Boechout (177) arrival is missing; L 9004 leaves Boechout 10:15 for Lier 10:25.
  // 2026-12-02 (+25 boarding delay): IC 9006 leaves 10:30 (planned 10:05), its Boechout arrival is
  //   missing but it left Boechout 10:41, so the 10:43 L 9008 to Lier (10:50) was catchable. An estimate
  //   of planned 10:18 + 25 = 10:43 hid it and read a definite 65.
  // 2026-12-03: L 9002 (10:05 -> Lier 10:30) has no official arrival at Lier.
  // 2026-12-04: L 9002 has no official departure from Antwerpen-Berchem.
  // 2026-12-05: L 9010 (10:05, Boechout 10:10, Lier 10:30) is verified; L 9012 from Duffel ends short at
  //   Boechout, its planned 10:13 departure on to Lier without an official time (like IC 2131 at Namen
  //   on 2026-10-12): past its last stop no route exists, so that is no gap.
  const store = tempStore();
  const header = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8").split("\n")[0];
  const BERCHEM = { ptcar: 139, name: "ANTWERPEN-BERCHEM" };
  const BOECHOUT = { ptcar: 177, name: "BOECHOUT" };
  const LIER = { ptcar: 732, name: "LIER" };
  type T = string | null;
  const at = (p: { ptcar: number; name: string }, planned: [T, T], real: [T, T]) => ({ ...p, planned, real });
  const ic9001 = (date: string) =>
    monthlyRows(date, "9001", "IC 30", "SNCB/NMBS", [at(BERCHEM, [null, "10:00:00"], [null, "10:00:00"]), at(LIER, ["10:15:00", null], ["11:20:00", null])]);
  const rows = [
    ...ic9001("01DEC2026"),
    ...monthlyRows("01DEC2026", "9002", "IC 30", "SNCB/NMBS", [
      at(BERCHEM, [null, "10:05:00"], [null, "10:05:00"]),
      at(BOECHOUT, ["10:10:00", "10:11:00"], [null, "10:11:00"]),
      at(LIER, ["10:20:00", null], ["10:50:00", null]),
    ]),
    ...monthlyRows("01DEC2026", "9004", "L 23", "SNCB/NMBS", [at(BOECHOUT, [null, "10:15:00"], [null, "10:15:00"]), at(LIER, ["10:25:00", null], ["10:25:00", null])]),
    ...ic9001("02DEC2026"),
    ...monthlyRows("02DEC2026", "9006", "IC 30", "SNCB/NMBS", [at(BERCHEM, [null, "10:05:00"], [null, "10:30:00"]), at(BOECHOUT, ["10:18:00", "10:19:00"], [null, "10:41:00"])]),
    ...monthlyRows("02DEC2026", "9008", "L 23", "SNCB/NMBS", [at(BOECHOUT, [null, "10:43:00"], [null, "10:43:00"]), at(LIER, ["10:50:00", null], ["10:50:00", null])]),
    ...ic9001("03DEC2026"),
    ...monthlyRows("03DEC2026", "9002", "L 23", "SNCB/NMBS", [at(BERCHEM, [null, "10:05:00"], [null, "10:05:00"]), at(LIER, ["10:30:00", null], [null, null])]),
    ...ic9001("04DEC2026"),
    ...monthlyRows("04DEC2026", "9002", "L 23", "SNCB/NMBS", [at(BERCHEM, [null, "10:05:00"], [null, null]), at(LIER, ["10:30:00", null], ["10:30:00", null])]),
    ...ic9001("05DEC2026"),
    ...monthlyRows("05DEC2026", "9010", "L 23", "SNCB/NMBS", [
      at(BERCHEM, [null, "10:05:00"], [null, "10:05:00"]),
      at(BOECHOUT, ["10:10:00", "10:11:00"], ["10:10:00", "10:11:00"]),
      at(LIER, ["10:30:00", null], ["10:30:00", null]),
    ]),
    ...monthlyRows("05DEC2026", "9012", "L 23", "SNCB/NMBS", [at({ ptcar: 336, name: "DUFFEL" }, [null, "10:00:00"], [null, "10:00:00"]), at(BOECHOUT, ["10:12:00", "10:13:00"], ["10:12:00", null])]),
  ];
  const file = join(store, "dec.csv");
  writeFileSync(file, `${[header, ...rows].join("\n")}\n`);
  const time = (date: string, hhmm: string) => Date.parse(`${date}T${hhmm}:00+01:00`);
  const end = (date: string, station: string, id: string, hhmm: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(time(date, hhmm) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.IC9001",
    vehicleinfo: { shortname: "IC 9001" },
  });
  const timetable = (date: string) => ({
    status: 200,
    body: JSON.stringify({ connection: [{ departure: end(date, "Antwerpen-Berchem", "BE.NMBS.008821121", "10:00"), arrival: end(date, "Lier", "BE.NMBS.008821311", "10:15") }] }),
  });
  const dates = ["2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"];
  const served = Object.fromEntries(dates.map((date) => [connectionsUrl("Antwerpen-Berchem", "Lier", time(date, "10:00")), timetable(date)]));
  const d = () => ({ ...cached(), fetch: fixtureFetch(served, { irail: false }) });
  const route = ["--from", "Antwerpen-Berchem", "--to", "Lier", "--dep", "10:00", "--store", store];
  const claimOf = (out: unknown) => runClaim([], { readInput: async () => JSON.stringify(out) });

  before(async () => {
    await runIngest(["--month", "2026-12", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
  });

  it("never estimates a missing intermediate arrival: 35 min on the verified route, not definite, never a definite 65 (2026-12-01)", async () => {
    const out = await check(["--date", "2026-12-01", ...route], d());
    assert.deepEqual([out.trainsTaken, out.actualArrival, out.delayMinutes], [["IC 9002"], "2026-12-01T10:50:00+01:00", 35]);
    assert.equal(out.certainty.definite, false);
    assert.match(out.certainty.reasons[0], /skipped stops with a planned time but no official one.*IC 9002 at Boechout \(planned arrival 10:10:00, no official time\)/);
    await assert.rejects(claimOf(out), (err) => err instanceof CliError && err.code === "claim_not_eligible");
  });

  it("never estimates an arrival from the boarding delay, which hid a catchable connection (2026-12-02)", async () => {
    const out = await check(["--date", "2026-12-02", ...route], d());
    assert.deepEqual([out.trainsTaken, out.delayMinutes, out.certainty.definite], [["IC 9001"], 65, false]);
    assert.match(out.certainty.reasons[0], /IC 9006 at Boechout \(planned arrival 10:18:00, no official time\)/);
    await assert.rejects(claimOf(out), (err) => err instanceof CliError && err.code === "claim_not_eligible" && /not definite: the alternative search skipped/.test(err.message));
  });

  it("makes a missing arrival or departure on an alternative uncertain, so scan reports unknown and lists no claim (2026-12-01..04)", async () => {
    const departure = await check(["--date", "2026-12-04", ...route], d());
    assert.deepEqual([departure.delayMinutes, departure.fastestAlternative], [65, null]);
    assert.match(departure.certainty.reasons[0], /L 9002 at Antwerpen-Berchem \(planned departure 10:05:00, no official time\)/);

    const scanned: any = (await runScan([...route, "--since", "2026-12-01", "--until", "2026-12-04"], d())).output;
    assert.deepEqual(scanned.days.map((day: any) => [day.date, day.status]), dates.slice(0, 4).map((date) => [date, "unknown"]));
    assert.match(scanned.days[2].reason, /L 9002 at Lier \(planned arrival 10:30:00, no official time\)/);
    assert.match(scanned.days[2].nextStep, /delay-certificate/);
    assert.deepEqual([scanned.claims, scanned.summary.delayed60], [[], 0]);
  });

  it("takes a train that ended short as ending there, not as a gap (2026-12-05)", async () => {
    const out = await check(["--date", "2026-12-05", ...route], d());
    assert.deepEqual([out.trainsTaken, out.delayMinutes, out.certainty], [["L 9010"], 15, { definite: true, reasons: [], nextSteps: [] }]);
  });
});

describe("a real reroute whose connecting train lacks its official departure", () => {
  // Real 2026-09-16 Veurne -> Antwerpen-Berchem 13:01 (fixture rows) with S32 2364's Antwerpen-Zuid
  // departure (15:49:56) blanked. With --min-transfer 12, the traveller on IC 3035 (Antwerpen-Zuid
  // 15:06:18) could have taken it; taking it as on time (15:07) read a definite 62:26.
  const store = tempStore();
  const lines = readFileSync(infrabelFixture("monthly-202609.csv"), "utf8").split("\n");
  const slice = lines.filter((l) => l.startsWith("16SEP2026,")).map((l) => {
    const f = l.split(",");
    if (f[2] === "2364" && f[7] === "64") f[12] = f[13] = f[19] = "";
    return f.join(",");
  });
  const file = join(store, "sep.csv");
  writeFileSync(file, `${[lines[0], ...slice].join("\n")}\n`);
  const time = (hhmm: string) => Date.parse(`2026-09-16T${hhmm}:00+02:00`);
  const end = (station: string, id: string, hhmm: string) => ({
    station,
    stationinfo: { id, name: station },
    time: String(time(hhmm) / 1000),
    delay: "0",
    canceled: "0",
    vehicle: "BE.NMBS.IC3035",
    vehicleinfo: { shortname: "IC 3035" },
  });
  const timetable = { departure: end("Veurne", "BE.NMBS.008892338", "13:01"), arrival: end("Antwerpen-Berchem", "BE.NMBS.008821121", "15:07") };
  const served = { [connectionsUrl("Veurne", "Antwerpen-Berchem", time("13:01"))]: { status: 200, body: JSON.stringify({ connection: [timetable] }) } };
  const route = ["--from", "Veurne", "--to", "Antwerpen-Berchem", "--dep", "13:01", "--min-transfer", "12", "--store", store];
  const d = () => ({ ...cached(), fetch: fixtureFetch(served, { irail: false }) });

  before(async () => {
    await runIngest(["--month", "2026-09", "--file", file, "--store", store], { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points } }), now: () => NOW });
  });

  it("is not definite: scan reports unknown and claim refuses", async () => {
    const out = await check(["--date", "2026-09-16", ...route], d());
    assert.equal(out.certainty.definite, false);
    assert.ok(out.certainty.reasons.some((r: string) => r.includes("S32 2364 at Antwerpen-Zuid (planned departure 15:07:00, no official time)")));
    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(out) }), (err) => err instanceof CliError && err.code === "claim_not_eligible");

    const scanned: any = (await runScan([...route, "--since", "2026-09-16", "--until", "2026-09-16"], d())).output;
    assert.deepEqual([scanned.days[0].status, scanned.claims], ["unknown", []]);
  });
});

describe("scan never counts a timetable assumption as a measured day", () => {
  // Synthetic iRail realtime for 2026-12-05 (no Infrabel day cached): IC 9101 reaches Lier 20 min late,
  // L 9102 left on time, so the traveller reroutes onto L 9104, whose response carries no realtime.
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
  const planned = {
    departure: end("Antwerpen-Berchem", BERCHEM, "10:00", 0, "IC 9101"),
    arrival: end("Turnhout", TURNHOUT, "10:50", 0, "L 9102"),
    vias: { via: [{ arrival: end("Lier", LIER, "10:15", 20, "IC 9101"), departure: end("Lier", LIER, "10:20", 0, "L 9102") }] },
  };
  const reroute = { departure: end("Lier", LIER, "10:50", 0, "L 9104"), arrival: end("Turnhout", TURNHOUT, "11:20", 0, "L 9104") };
  const body = (...connection: unknown[]) => ({ status: 200, body: JSON.stringify({ connection }) });
  const served = {
    [connectionsUrl("Antwerpen-Berchem", "Turnhout", at("10:00"))]: body(planned),
    [connectionsUrl(BERCHEM, TURNHOUT, at("09:30"))]: body(),
    [connectionsUrl(BERCHEM, TURNHOUT, at("10:00"))]: body(),
    [connectionsUrl(LIER, TURNHOUT, at("10:07"))]: body(reroute),
    [connectionsUrl(LIER, TURNHOUT, at("10:37"))]: body(reroute),
  };
  const route = ["--from", "Antwerpen-Berchem", "--to", "Turnhout", "--dep", "10:00"];
  const d = () => ({ ...deps(), fetch: fixtureFetch(served, { irail: false }), now: () => NOW });

  it("reports unknown when the reroute's arrival has no actual (check still lists the assumption)", async () => {
    const out = await check(["--date", "2026-12-05", ...route], d());
    assert.equal(out.delayMinutes, 30);
    assert.deepEqual(out.trainsTaken, ["IC 9101", "L 9104"]);
    assert.deepEqual(out.fastestAlternative.assumedOnTime, ["L 9104"]);
    assert.deepEqual(out.certainty, {
      definite: false,
      reasons: ["the computed arrival (11:20) assumes L 9104 ran on time: no actual time for them on 2026-12-05"],
      nextSteps: [`Get the delay certificate (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back) and run check with manual actuals. Or rerun check with --delay "TRAIN=MIN" for L 9104.`],
    });

    const scanned: any = (await runScan([...route, "--since", "2026-12-05", "--until", "2026-12-05"], d())).output;
    assert.deepEqual(scanned.days.map((day: any) => [day.status, day.delayMinutes ?? null]), [["unknown", null]]);
    assert.match(scanned.days[0].reason, /assumes L 9104 ran on time/);
    assert.match(scanned.days[0].nextStep, /delay-certificate.*--delay "TRAIN=MIN" for L 9104/);
    assert.deepEqual([scanned.claims, scanned.frequentDelays.dates], [[], []]);
  });
});

describe("check on a date without cached data", () => {
  it("says when the month will be published and how to ingest it", async () => {
    const out = await check(["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"], { ...deps(), now: () => NOW });
    assert.equal(out.planned.basis, "irail");
    assert.equal(out.actualArrival, null);
    assert.ok(out.notes.some((n: string) => n.includes("Infrabel publishes 2026-12 around 2027-01-05") && n.includes("ingest --month 2026-12")));
    assert.ok(out.notes.some((n: string) => n.includes("delay-certificate")));
  });

  it("points to the D-1 ingest for yesterday", async () => {
    const evening = Date.parse("2026-12-05T21:00:00+01:00");
    const out = await check(["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"], { ...deps(), now: () => evening });
    assert.ok(out.notes.some((n: string) => n.includes("ingest --yesterday")));
  });
});

describe("scan", () => {
  it("classifies every date and collects claims (2026-10-05..12, Mon/Tue/Wed/Sat)", async () => {
    // 10-12 is not in the store.
    const result = await runScan(
      ["--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--since", "2026-10-05", "--until", "2026-10-12", "--weekdays", "mon,tue,wed,sat", "--ticket", "season", "--price", "12.5"],
      cached(),
    );
    const out: any = result.output;

    assert.equal(out.schema, "sncb-delay/scan@1");
    assert.match(out.caveat, /not proof you rode it.*valid ticket.*confirm each date before claiming/);
    assert.deepEqual(
      out.days.map((d: any) => [d.date, d.weekday, d.status, d.delayMinutes ?? null]),
      [
        ["2026-10-05", "mon", "ok", 1],
        ["2026-10-06", "tue", "delayed", 59],
        ["2026-10-07", "wed", "delayed", 60],
        ["2026-10-10", "sat", "no-departure", null],
        ["2026-10-12", "mon", "unknown", null],
      ],
    );
    assert.equal(out.days[1].reached60, false, "59:48 is not 60 minutes");
    assert.deepEqual(out.summary, { dates: 5, delayed: 2, delayed60: 1, ok: 1, unknown: 1, noDeparture: 1 });
    const unknown = out.days[4];
    assert.match(unknown.nextStep, /sncb-delay ingest --month 2026-10/);

    assert.equal(out.claims.length, 1);
    const claim = out.claims[0];
    assert.equal(claim.date, "2026-10-07");
    assert.deepEqual(claim.form.trainsTaken, ["S32 2367", "IC 4239"]);
    assert.equal(claim.actualArrival, "2026-10-07T19:38:24+02:00");
    assert.equal(claim.delaySeconds, 3624);
    assert.equal(claim.form.actualArrival, "19:38");
    assert.equal(claim.form.delayMinutes, 60);
    assert.equal(claim.form.claimDeadline, "2027-01-07");
    assert.equal(claim.deadlinePassed, false);
    assert.equal(claim.evidence[1].alighting.delaySeconds, 24);

    assert.equal(out.frequentDelays.appliesToTicket, true);
    assert.deepEqual(out.frequentDelays.dates, ["2026-10-06", "2026-10-07"]);
    assert.equal(out.frequentDelays.reached, false);
    assert.ok(out.frequentDelays.conditions.some((c: string) => c.includes("10 delays")));
    assert.deepEqual(out.attribution.map((a: any) => a.license.slice(0, 7)), ["CC BY 4", "CC0 1.0"]);
  });

  it("rejects spans over 366 days and inverted ranges", async () => {
    const base = ["--from", "A", "--to", "B", "--dep", "17:06"];
    for (const span of [["2025-01-01", "2026-01-02"], ["2026-10-02", "2026-10-01"]]) {
      await assert.rejects(runScan([...base, "--since", span[0]!, "--until", span[1]!], cached()), (err: unknown) => err instanceof CliError && err.code === "usage");
    }
  });
});

describe("store location", () => {
  it("follows the platform and SNCB_DELAY_STORE", () => {
    assert.equal(defaultStoreDir({}, "darwin", "/Users/x"), "/Users/x/Library/Application Support/sncb-delay");
    assert.equal(defaultStoreDir({}, "linux", "/home/x"), "/home/x/.local/share/sncb-delay");
    assert.equal(defaultStoreDir({ XDG_DATA_HOME: "/data" }, "linux", "/home/x"), "/data/sncb-delay");
    assert.equal(defaultStoreDir({ SNCB_DELAY_STORE: "/elsewhere" }, "darwin", "/Users/x"), "/elsewhere");
  });
});
