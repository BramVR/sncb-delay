import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { runCheck, runClaim } from "../src/cli.ts";
import { CliError } from "../src/errors.ts";
import { ACCEPTANCE, AUTUMN_NIGHT, autumnNightDeps, deps, keysDeep, oneTrainArgs, oneTrainDeps } from "./helpers.ts";

type Check = any;

async function check(args: string[], inputs: Record<string, string> = {}): Promise<Check> {
  const result = await runCheck(args, deps(inputs));
  assert.equal(result.code, 0);
  return result.output;
}

const legSummary = (legs: any[]) =>
  legs.map((l) => `${l.train} ${l.from.station.name} ${l.from.planned.slice(11, 16)} -> ${l.to.station.name} ${l.to.planned.slice(11, 16)}`);

describe("check", () => {
  it("returns the planned itinerary and refuses to invent actuals when iRail has no realtime", async () => {
    const d = deps();
    const out: Check = (await runCheck([...ACCEPTANCE, "--ticket", "flex"], d)).output;

    assert.deepEqual(legSummary(out.planned.legs), [
      "S32 2567 Puurs 17:06 -> Antwerpen-Berchem 17:42",
      "IC 4238 Antwerpen-Berchem 17:52 -> Turnhout 18:38",
    ]);
    assert.equal(out.planned.departure, "2026-12-04T17:06:00+01:00");
    assert.equal(out.planned.arrival, "2026-12-04T18:38:00+01:00");
    assert.equal(out.actuals.available, false);
    assert.deepEqual(out.actuals.sources, []);
    assert.equal(out.actuals.tried[0].source, "irail");
    assert.equal(out.actualArrival, null);
    assert.equal(out.delayMinutes, null);
    assert.equal(out.compensation.tracks[0].reached, null);
    assert.ok(out.notes.some((n: string) => n.includes("delay-certificate")));
    assert.ok(!keysDeep(out).some((k) => k.startsWith("amount") || k === "priceEur"));
    assert.match(d.fetch.calls[0]!.userAgent!, /^sncb-delay\/\S+ \(\+https:\/\/github\.com\/BramVR\/sncb-delay\)$/);
  });

  it("finds the fastest catchable alternative after a missed transfer (25 min late)", async () => {
    const out = await check([...ACCEPTANCE, "--ticket", "flex", "--delay", "S32 2567=25"]);

    assert.equal(out.actuals.available, true);
    assert.deepEqual(out.actuals.sources, [{ kind: "manual", label: "--delay/--observed-arrival flags" }]);
    assert.deepEqual(
      out.missedConnections.map((m: any) => [m.atStation.name, m.train, m.arrivedAt, m.reason]),
      [["Antwerpen-Berchem", "IC 4238", "2026-12-04T18:07:00+01:00", "missed"]],
    );
    assert.deepEqual(legSummary(out.fastestAlternative.legs), ["IC 4239 Antwerpen-Berchem 18:52 -> Turnhout 19:38"]);
    assert.deepEqual(out.fastestAlternative.assumedOnTime, ["IC 4239"]);
    assert.equal(out.actualArrival, "2026-12-04T19:38:00+01:00");
    assert.equal(out.arrivalBasis, "computed");
    assert.equal(out.delayMinutes, 60);
    assert.deepEqual(
      out.compensation.tracks.map((t: any) => [t.track, t.reached, t.claimDeadline]),
      [["occasional-long-delay", true, "2027-03-04"]],
    );
  });

  it("catches the L train via Lier when only 15 min late", async () => {
    const out = await check([...ACCEPTANCE, "--ticket", "flex", "--delay", "S32 2567=15"]);

    assert.deepEqual(legSummary(out.fastestAlternative.legs), [
      "L 2867 Antwerpen-Berchem 18:04 -> Lier 18:17",
      "IC 3416 Lier 18:22 -> Turnhout 18:53",
    ]);
    assert.equal(out.actualArrival, "2026-12-04T18:53:00+01:00");
    assert.equal(out.delayMinutes, 15);
    assert.equal(out.compensation.tracks[0].reached, false);
  });

  it("uses iRail realtime when the response carries it", async () => {
    const out = await check(["--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06"]);

    assert.equal(out.actuals.available, true);
    assert.equal(out.actuals.sources[0].kind, "irail");
    assert.deepEqual(out.planned.legs.map((l: any) => [l.train, l.to.delay]), [["S32 2559", 1], ["IC 4230", 2]]);
    assert.equal(out.actualArrival, "2026-12-06T10:49:00+01:00");
    assert.equal(out.delayMinutes, 2);
  });

  it("treats realtime for stops that have not happened yet as unknown", async () => {
    const beforeArrival = Date.parse("2026-12-06T10:00:00+01:00");
    const out: Check = (
      await runCheck(["--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06"], {
        ...deps(),
        now: () => beforeArrival,
      })
    ).output;

    assert.equal(out.actuals.available, false);
    assert.equal(out.actualArrival, null);
    assert.equal(out.planned.legs[0].to.delay, 1);
    assert.equal(out.planned.legs[0].to.forecast, undefined);
    assert.equal(out.planned.legs[1].to.forecast, true);
  });

  it("does not report an arrival that is still in the future", async () => {
    const beforeArrival = Date.parse("2026-12-06T10:00:00+01:00");
    const out: Check = (
      await runCheck(["--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--delay", "IC 4230=70"], {
        ...deps(),
        now: () => beforeArrival,
      })
    ).output;

    assert.equal(out.actuals.available, false);
    assert.equal(out.actualArrival, null);
    assert.equal(out.delayMinutes, null);
    assert.equal(out.compensation.tracks[0].reached, null);
    assert.ok(out.notes.some((n: string) => n.includes("not finished")));
  });

  it("ignores iRail realtime with --offline", async () => {
    const out = await check(["--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--offline"]);
    assert.equal(out.actuals.available, false);
    assert.equal(out.actualArrival, null);
  });

  describe("season ticket with a 35 min delay", () => {
    const actuals = JSON.stringify({
      source: "delay certificate",
      trains: { S322567: { arrivalDelay: 0 }, "IC 4238": { departureDelay: 0, arrivalDelay: 35 } },
    });

    it("counts the trip toward frequent delays and prints no money without --price", async () => {
      const out = await check([...ACCEPTANCE, "--ticket", "season", "--actuals", "cert.json"], { "cert.json": actuals });
      assert.equal(out.delayMinutes, 35);
      assert.deepEqual(out.actuals.sources, [{ kind: "manual", label: "delay certificate" }]);
      assert.deepEqual(
        out.compensation.tracks.map((t: any) => [t.track, t.reached]),
        [["occasional-long-delay", false], ["frequent-delays", true]],
      );
      const frequent = out.compensation.tracks[1];
      assert.deepEqual(frequent.filingWindow, { opens: "2027-06-04", closes: "2027-09-04", basis: "if this trip is the first qualifying delay" });
      assert.ok(!keysDeep(out).some((k) => k.startsWith("amount")));
    });

    it("adds amounts with --price", async () => {
      const out = await check([...ACCEPTANCE, "--ticket", "season", "--price", "10", "--actuals", "-"], { "-": actuals });
      assert.equal(out.compensation.tracks[0].amountEur, 0);
      assert.equal(out.compensation.tracks[1].amountEurPerQualifyingDelay, 5);
    });
  });

  it("takes min(observed, computed) when an observed arrival is given", async () => {
    const out = await check([...ACCEPTANCE, "--delay", "S32 2567=25", "--observed-arrival", "19:30"]);
    assert.equal(out.actualArrival, "2026-12-04T19:30:00+01:00");
    assert.equal(out.arrivalBasis, "min(observed, computed)");
    assert.equal(out.delayMinutes, 52);
  });

  it("uses the observed arrival alone when nothing can be computed", async () => {
    const out = await check([...ACCEPTANCE, "--observed-arrival", "19:45"]);
    assert.equal(out.actuals.available, true);
    assert.equal(out.arrivalBasis, "observed");
    assert.equal(out.delayMinutes, 67);
  });

  it("does not depend on the machine time zone", async () => {
    const original = process.env.TZ;
    const outputs: string[] = [];
    try {
      for (const tz of ["UTC", "Asia/Tokyo", "America/Los_Angeles"]) {
        process.env.TZ = tz;
        outputs.push(JSON.stringify(await check([...ACCEPTANCE, "--delay", "S32 2567=25"])));
      }
    } finally {
      if (original === undefined) delete process.env.TZ;
      else process.env.TZ = original;
    }
    assert.equal(new Set(outputs).size, 1);
    assert.equal(JSON.parse(outputs[0]!).planned.departure, "2026-12-04T17:06:00+01:00");
  });

  it("exits 2 and lists nearest departures when none matches --dep", async () => {
    await assert.rejects(runCheck(["--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:10"], deps()), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "no_matching_departure");
      assert.equal(err.exitCode, 2);
      assert.deepEqual((err.details!.nearest as any[])[0], { departure: "18:06", trains: ["S32 2568", "IC 4239"] });
      return true;
    });
  });

  it("rejects a date that does not exist", async () => {
    await assert.rejects(
      runCheck(["--date", "2026-02-30", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"], deps()),
      (err: unknown) => err instanceof CliError && err.code === "usage",
    );
  });

  it("reports an unreadable actuals file as an input error", async () => {
    await assert.rejects(
      runCheck([...ACCEPTANCE, "--actuals", "missing.json"], deps()),
      (err: unknown) => err instanceof CliError && err.code === "input_error",
    );
  });

  it("rejects a departure time inside the spring DST gap", async () => {
    await assert.rejects(
      runCheck(["--date", "2026-03-29", "--from", "Puurs", "--to", "Turnhout", "--dep", "02:30"], deps()),
      (err: unknown) => err instanceof CliError && err.code === "usage",
    );
  });

  it("is not definite with an observed arrival in the repeated autumn hour (02:30 on 2026-10-25)", async () => {
    const run = async (observed: string) => (await runCheck([...AUTUMN_NIGHT, "--offline", "--observed-arrival", observed], autumnNightDeps(0))).output as Check;
    const ambiguous = await run("02:30");
    // The instance nearest the planned 01:50+02:00; the other is as likely.
    assert.deepEqual([ambiguous.actualArrival, ambiguous.arrivalBasis, ambiguous.certainty.definite], ["2026-10-25T02:30:00+02:00", "observed", false]);
    assert.deepEqual(ambiguous.certainty.reasons, [
      "the observed arrival 02:30 (--delay/--observed-arrival flags) falls in the hour repeated by the autumn clock change, so it names two instants an hour apart",
    ]);
    assert.match(ambiguous.certainty.nextSteps[0], /--delay "TRAIN=MIN" instead of an observed arrival/);
    // An hour later the wall time names one instant.
    assert.equal((await run("03:30")).certainty.definite, true);
  });

  // The reviewer's case: realtime puts the arrival at 01:30+02:00, 70 min late. The observed 02:10 is later
  // under either reading, so check used 01:30 and the wall time's two instants change nothing.
  it("stays definite when an observed arrival in the repeated autumn hour is later than the computed one", async () => {
    const departure = "2026-10-25T00:10:00+02:00";
    const deps = oneTrainDeps(departure, "2026-10-25T00:20:00+02:00", 4200);
    const out = (await runCheck([...oneTrainArgs(departure), "--ticket", "flex", "--observed-arrival", "02:10"], deps)).output as Check;
    assert.deepEqual([out.actualArrival, out.arrivalBasis, out.delayMinutes, out.certainty], [
      "2026-10-25T01:30:00+02:00",
      "min(observed, computed)",
      70,
      { definite: true, reasons: [], nextSteps: [] },
    ]);
    assert.equal(((await runClaim([], { readInput: async () => JSON.stringify(out) })).output as any).form.delayMinutes, 70);
  });

  // --dep 02:50 names 02:50+01:00, but the one train left at 02:50+02:00 and was planned at 02:00+01:00.
  // 02:10 is 02:10+01:00 the same night, nearest the plan, not 02:10 the next day (1,450 min, definite).
  it("places an observed arrival nearest the selected train's planned arrival (02:50+02:00, planned 02:00+01:00, observed 02:10)", async () => {
    const departure = "2026-10-25T02:50:00+02:00";
    const deps = oneTrainDeps(departure, "2026-10-25T02:00:00+01:00", 0);
    const out = (await runCheck([...oneTrainArgs(departure), "--offline", "--ticket", "flex", "--observed-arrival", "02:10"], deps)).output as Check;
    assert.deepEqual([out.planned.departure, out.actualArrival, out.delayMinutes, out.certainty.definite], [departure, "2026-10-25T02:10:00+01:00", 10, false]);
    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(out) }), (err) => err instanceof CliError && err.code === "claim_not_eligible");
  });

  it("reads an observed arrival past midnight as the next day when that is nearest the planned arrival (23:30, planned 23:55, observed 00:20)", async () => {
    const departure = "2026-12-04T23:30:00+01:00";
    const deps = oneTrainDeps(departure, "2026-12-04T23:55:00+01:00", 0);
    const out = (await runCheck([...oneTrainArgs(departure), "--offline", "--observed-arrival", "00:20"], deps)).output as Check;
    assert.deepEqual([out.actualArrival, out.delayMinutes, out.certainty.definite], ["2026-12-05T00:20:00+01:00", 25, true]);
  });

  // The reviewer's case A: an HH:MM has no seconds, so 17:10 against a 17:10:20 departure is the same
  // minute, 20 min early, not 17:10 the next day (a definite 1,420-min claim).
  it("reads an observed arrival in the departure's own minute as that day (17:10:20, planned 17:30, observed 17:10)", async () => {
    const departure = "2026-12-04T17:10:20+01:00";
    const deps = oneTrainDeps(departure, "2026-12-04T17:30:00+01:00", 0);
    const out = (await runCheck([...oneTrainArgs(departure), "--offline", "--ticket", "flex", "--observed-arrival", "17:10"], deps)).output as Check;
    assert.deepEqual([out.actualArrival, out.delayMinutes], ["2026-12-04T17:10:00+01:00", -20]);
    await assert.rejects(runClaim([], { readInput: async () => JSON.stringify(out) }), (err) => err instanceof CliError && err.code === "claim_not_eligible");
  });

  // The reviewer's case B: 17:00 is nearest the planned 17:30 that day, and the train had not left yet
  // (main read it as 17:00 the next day, a 1,410-min claim).
  it("rejects an observed arrival before the train was due to leave (17:10:20, planned 17:30, observed 17:00)", async () => {
    const departure = "2026-12-04T17:10:20+01:00";
    await assert.rejects(
      runCheck([...oneTrainArgs(departure), "--offline", "--observed-arrival", "17:00"], oneTrainDeps(departure, "2026-12-04T17:30:00+01:00", 0)),
      (err: unknown) => err instanceof CliError && err.code === "invalid_actuals" && /before the train was due to leave Puurs at 17:10:00/.test(err.message),
    );
  });

  // Before the selected train's actual departure is fine: the traveller was at Puurs from 17:10 and could
  // have taken any train after it.
  it("accepts an observed arrival before the train's actual departure (17:10 left 30 min late, observed 17:35)", async () => {
    const departure = "2026-12-04T17:10:00+01:00";
    const out = (await runCheck([...oneTrainArgs(departure), "--observed-arrival", "17:35"], oneTrainDeps(departure, "2026-12-04T17:30:00+01:00", 1800))).output as Check;
    assert.deepEqual([out.actualArrival, out.arrivalBasis, out.delayMinutes], ["2026-12-04T17:35:00+01:00", "min(observed, computed)", 5]);
  });

  // 14:00 that day is 12 h 10 min after the planned 01:50; the next day is further.
  it("rejects an observed arrival more than 12 hours from the planned arrival (01:40, planned 01:50, observed 14:00)", async () => {
    const departure = "2026-12-04T01:40:00+01:00";
    await assert.rejects(
      runCheck([...oneTrainArgs(departure), "--offline", "--observed-arrival", "14:00"], oneTrainDeps(departure, "2026-12-04T01:50:00+01:00", 0)),
      (err: unknown) => err instanceof CliError && err.code === "invalid_actuals" && /within 12 hours of the planned arrival/.test(err.message),
    );
  });

  it("rejects an observed arrival inside the spring DST gap", async () => {
    await assert.rejects(
      runCheck(["--date", "2026-03-29", "--from", "Puurs", "--to", "Turnhout", "--dep", "01:00", "--observed-arrival", "02:30"], deps()),
      (err: unknown) => err instanceof CliError && err.code === "invalid_actuals",
    );
  });

  it("rejects delays too large to be real", async () => {
    await assert.rejects(
      runCheck([...ACCEPTANCE, "--delay", "S32 2567=1000000000000"], deps()),
      (err: unknown) => err instanceof CliError && err.code === "invalid_actuals",
    );
  });

  it("rejects unknown keys in the actuals file", async () => {
    const bad = JSON.stringify({ trains: { "IC 4238": { arrivalDelai: 5 } } });
    await assert.rejects(runCheck([...ACCEPTANCE, "--actuals", "x"], deps({ x: bad })), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "invalid_actuals");
      return true;
    });
  });
});
