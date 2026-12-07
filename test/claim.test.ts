import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { describe, it } from "node:test";
import { runCheck, runClaim } from "../src/cli.ts";
import { CliError } from "../src/errors.ts";
import { toIso } from "../src/time.ts";
import { ACCEPTANCE, AUTUMN_NIGHT, autumnNightDeps, deps } from "./helpers.ts";

async function checkJson(extra: string[]): Promise<string> {
  return JSON.stringify((await runCheck([...ACCEPTANCE, "--ticket", "flex", ...extra], deps())).output);
}

function claim(args: string[], check: string) {
  return runClaim(args, { readInput: async () => check });
}

function refusal(err: unknown): boolean {
  assert.ok(err instanceof CliError);
  assert.equal(err.code, "claim_not_eligible");
  assert.equal(err.exitCode, 3);
  return true;
}

// The reroute IC 4239 has no realtime in the fixtures: give it a known delay so the result is definite.
const LATE_25 = ["--delay", "S32 2567=25", "--delay", "IC 4239=0"];

describe("claim", () => {
  it("prints form values when the 60 min threshold is reached", async () => {
    const result = await claim([], await checkJson(LATE_25));
    const out = result.output as any;
    assert.equal(result.code, 0);
    assert.equal(out.submit, "manual: log in to My NMBS and paste these values");
    assert.equal(out.warning, undefined);
    assert.deepEqual(out.form, {
      travelDate: "2026-12-04",
      from: "Puurs",
      to: "Turnhout",
      plannedDeparture: "17:06",
      plannedArrival: "18:38",
      trains: ["S32 2567", "IC 4238"],
      trainsTaken: ["S32 2567", "IC 4239"],
      actualArrival: "19:38",
      delayMinutes: 60,
      ticketType: "flex",
      track: "occasional-long-delay",
      claimDeadline: "2027-03-04",
      delayCertificateUrl: "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate",
      compensationInfoUrl: "https://www.belgiantrain.be/nl/support/customer-service/compensation",
    });
  });

  it("prints copy-paste text with --format text", async () => {
    const result = await claim(["--format", "text"], await checkJson(LATE_25));
    const text = result.output as string;
    assert.match(text, /^trainsTaken: S32 2567 -> IC 4239$/m);
    assert.match(text, /^actualArrival: 19:38$/m);
    assert.match(text, /^submit: manual: log in to My NMBS/m);
  });

  it("refuses below the threshold", async () => {
    await assert.rejects(claim([], await checkJson(["--delay", "S32 2567=15"])), refusal);
  });

  it("refuses when the actual arrival is unknown", async () => {
    await assert.rejects(claim([], await checkJson([])), refusal);
  });

  it("refuses a result that is not definite and lists why, also under --force", async () => {
    const check = await checkJson(["--delay", "S32 2567=25"]);
    assert.deepEqual(JSON.parse(check).certainty.definite, false);
    await assert.rejects(claim([], check), (err) => {
      refusal(err);
      assert.match((err as Error).message, /not definite: the computed arrival \(19:38\) assumes IC 4239 ran on time/);
      return true;
    });
    const out = (await claim(["--force"], check)).output as any;
    assert.match(out.warning, /^forced: the result is not definite: the computed arrival \(19:38\) assumes IC 4239 ran on time/);
    assert.equal(out.form.delayMinutes, 60);
  });

  it("accepts a check@1 saved by main (349f23c), which has no basis or certainty, as main's claim did", async () => {
    const saved = readFileSync(new URL("./fixtures/check-main-349f23c.json", import.meta.url), "utf8");
    assert.equal(JSON.parse(saved).planned.basis, undefined);
    const out = (await claim([], saved)).output as any;
    assert.equal(out.warning, undefined);
    assert.deepEqual([out.form.trainsTaken, out.form.actualArrival, out.form.delayMinutes], [["S32 2567", "IC 4239"], "19:38", 60]);
  });

  // main read an observed 17:00 for a 17:10 departure as 17:00 the next day: a saved 1,410-min delay.
  it("refuses a legacy check whose arrival is more than 12 h from the plan, but not a version-2 one", async () => {
    const doc = JSON.parse(readFileSync(new URL("./fixtures/check-main-349f23c.json", import.meta.url), "utf8"));
    const [leg] = doc.planned.legs;
    const legs = [{ ...leg, from: { ...leg.from, planned: "2026-12-04T17:10:00+01:00" }, to: { ...leg.to, planned: "2026-12-04T17:30:00+01:00" } }];
    const rolled = {
      ...doc,
      planned: { ...doc.planned, departure: "2026-12-04T17:10:00+01:00", arrival: "2026-12-04T17:30:00+01:00", legs },
      actualArrival: "2026-12-05T17:00:00+01:00",
      arrivalBasis: "observed",
      delayMinutes: 1410,
      missedConnections: [],
      fastestAlternative: null,
      fasterIfOnTime: null,
    };
    await assert.rejects(claim([], JSON.stringify(rolled)), (err) => {
      refusal(err);
      assert.match((err as Error).message, /not definite: observed arrival more than 12 h from the plan; rerun check/);
      return true;
    });
    // 12 h late exactly is still within the bound.
    const atBound = { ...rolled, actualArrival: "2026-12-05T05:30:00+01:00", delayMinutes: 720 };
    assert.equal(((await claim([], JSON.stringify(atBound))).output as any).form.delayMinutes, 720);
    // A version-2 document is judged by its own certainty.
    const current = { ...rolled, rulesVersion: 2, certainty: { definite: true, reasons: [], nextSteps: [] } };
    assert.equal(((await claim([], JSON.stringify(current))).output as any).form.delayMinutes, 1410);
  });

  it("refuses a branch-era check with an Infrabel-derived itinerary and no certainty (real 2026-09-21 Brussel-Zuid -> Luik-Guillemins)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-branch-infrabel-planned.json", import.meta.url), "utf8");
    assert.deepEqual([JSON.parse(saved).planned.basis, JSON.parse(saved).certainty, JSON.parse(saved).delayMinutes], ["infrabel-planned", undefined, 60]);
    await assert.rejects(claim([], saved), (err) => {
      refusal(err);
      assert.match((err as Error).message, /not definite: the itinerary was derived from Infrabel data/);
      return true;
    });
  });

  const LEGACY = "the trip is on the day of the autumn clock change, at or after its repeated hour, and was computed before the clock-change fix; rerun check";
  const refusedAsLegacy = (err: unknown) => refusal(err) && (err as Error).message.includes(`not definite: ${LEGACY}`);

  // Saved by 917f250's check from the real fixture rows, before the store read actual times in the
  // repeated autumn hour as missing.
  it("refuses a legacy check through the repeated autumn hour (real S1 1974, 2026-10-25)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-917f250-s1-1974.json", import.meta.url), "utf8");
    const doc = JSON.parse(saved);
    assert.deepEqual([doc.rulesVersion, doc.certainty.definite, doc.actualArrival, doc.delayMinutes], [undefined, true, "2026-10-25T02:09:26+01:00", 67]);
    await assert.rejects(claim([], saved), refusedAsLegacy);
    const out = (await claim(["--force"], saved)).output as any;
    assert.equal(out.warning, `forced: the result is not definite: ${LEGACY}`);
  });

  // The reviewer's case: the old store put a train's 02:01 at +02:00, where it was uncatchable, not at
  // +01:00, where it was caught and arrived 35 min late. The legacy document shows only the 75 min
  // through a later train, and no time in it falls in the repeated hour.
  it("refuses a legacy check whose trip window overlaps the repeated autumn hour though no saved time falls in it", async () => {
    const doc = JSON.parse(readFileSync(new URL("./fixtures/check-main-349f23c.json", import.meta.url), "utf8"));
    // A direct train: no saved instant but these three, which claim reads all of on a legacy document.
    const direct = (date: string, departure: string, arrival: string, actualArrival: string) => {
      const [leg] = doc.planned.legs;
      const legs = [{ ...leg, from: { ...leg.from, planned: departure }, to: { ...leg.to, planned: arrival } }];
      return { ...doc, query: { ...doc.query, date }, planned: { ...doc.planned, departure, arrival, legs }, actualArrival, delayMinutes: 75, missedConnections: [], fastestAlternative: null };
    };
    const legacy = direct("2026-10-25", "2026-10-25T01:40:00+02:00", "2026-10-25T01:50:00+02:00", "2026-10-25T03:05:00+01:00");
    await assert.rejects(claim([], JSON.stringify(legacy)), refusedAsLegacy);
    // The same trip a day earlier, nowhere near the clock change, still claims.
    const plain = direct("2026-10-24", "2026-10-24T01:40:00+02:00", "2026-10-24T01:50:00+02:00", "2026-10-24T03:05:00+02:00");
    assert.equal(((await claim([], JSON.stringify(plain))).output as any).form.delayMinutes, 75);
  });

  // The reviewer's case: a genuine 917f250 check planned at 03:00+01:00 on the autumn change, where the
  // old store put the traveller's own reroute boarding an hour early (02:55+02:00). The planned trip
  // misses the repeated hour; the saved boarding does not. A fresh check gives 90 min, not definite.
  it("refuses a legacy check whose saved boarding falls in the repeated autumn hour before the planned departure", async () => {
    const doc = JSON.parse(readFileSync(new URL("./fixtures/check-917f250-puurs-2026-10-07.json", import.meta.url), "utf8"));
    const shift = Date.parse("2026-10-25T03:00:00+01:00") - Date.parse(doc.planned.departure);
    const moved = JSON.parse(JSON.stringify(doc), (_, v) => (typeof v === "string" && /^2026-10-07T/.test(v) ? toIso(Date.parse(v) + shift) : v));
    moved.query.date = "2026-10-25";
    assert.deepEqual([moved.planned.departure, moved.actualArrival, moved.delayMinutes], ["2026-10-25T03:00:00+01:00", "2026-10-25T05:32:24+01:00", 60]);
    // Refused even with no saved time in the repeated hour: on the change day after it, a genuine 917f250
    // check can keep every time outside the hour (history.test.ts, --dep 03:02).
    await assert.rejects(claim([], JSON.stringify(moved)), refusedAsLegacy);
    moved.actuals.evidence[0].boarding.actual = "2026-10-25T02:55:00+02:00";
    await assert.rejects(claim([], JSON.stringify(moved)), refusedAsLegacy);
  });

  // iRail times are epochs: arrival 02:02+01:00 on the autumn change is one instant, and check@1 at
  // rulesVersion 2 needs no rerun. 72 min late.
  it("claims a current check with iRail realtime in the repeated hour, and asks a legacy copy to rerun check", async () => {
    const result = await runCheck([...AUTUMN_NIGHT, "--ticket", "flex"], autumnNightDeps(4320));
    const check = result.output as any;
    assert.deepEqual([check.rulesVersion, check.planned.basis, check.actualArrival, check.delayMinutes, check.certainty.definite], [2, "irail", "2026-10-25T02:02:00+01:00", 72, true]);

    const out = await claim([], JSON.stringify(check));
    assert.equal(out.code, 0);
    assert.deepEqual([(out.output as any).warning, (out.output as any).form.actualArrival], [undefined, "02:02"]);

    const { rulesVersion, ...legacy } = check;
    await assert.rejects(claim([], JSON.stringify(legacy)), refusedAsLegacy);
  });

  it("still claims a saved check outside the repeated hour (real 2026-10-07 Puurs -> Turnhout)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-917f250-puurs-2026-10-07.json", import.meta.url), "utf8");
    assert.equal(JSON.parse(saved).actuals.evidence.length, 2);
    const out = (await claim([], saved)).output as any;
    assert.equal(out.warning, undefined);
    assert.deepEqual([out.form.trainsTaken, out.form.actualArrival, out.form.delayMinutes], [["S32 2367", "IC 4239"], "19:38", 60]);
  });

  // The reviewer's case: free text is no time of the trip, even when it reads like one.
  it("still claims a saved check whose provenance label holds an ISO time in the repeated autumn hour", async () => {
    const doc = JSON.parse(readFileSync(new URL("./fixtures/check-917f250-puurs-2026-10-07.json", import.meta.url), "utf8"));
    doc.actuals.source = "2026-10-25T03:15:00+01:00";
    const out = (await claim([], JSON.stringify(doc))).output as any;
    assert.deepEqual([out.warning, out.form.delayMinutes], [undefined, 60]);
  });

  // check never writes reached: true below 60, but a hand-edited document can.
  it("refuses an edited check whose delay is below 60 or missing though the 60 track says reached", async () => {
    const doc = JSON.parse(await checkJson(LATE_25));
    for (const delay of [59, null]) {
      doc.delayMinutes = delay;
      await assert.rejects(claim([], JSON.stringify(doc)), (err) => refusal(err) && (err as CliError).message.includes(`delay of ${delay} min is below 60`));
    }
  });

  it("prints with a warning under --force", async () => {
    const out = (await claim(["--force"], await checkJson(["--delay", "S32 2567=15"]))).output as any;
    assert.match(out.warning, /forced/);
    assert.equal(out.form.delayMinutes, 15);
  });

  it("rejects input that is not a check result", async () => {
    await assert.rejects(claim([], '{"error":{"code":"usage"}}'), (err) => err instanceof CliError && err.code === "invalid_check");
  });

  it("rejects a check document with malformed fields", async () => {
    const valid = JSON.parse(await checkJson(LATE_25));
    for (const broken of [
      { ...valid, certainty: { definite: "yes", reasons: [] } },
      { ...valid, compensation: { ...valid.compensation, tracks: {} } },
      { ...valid, compensation: { ...valid.compensation, tracks: [null] } },
      { ...valid, planned: { ...valid.planned, legs: [{}] } },
      { ...valid, actualArrival: "19:38" },
      { ...valid, planned: { ...valid.planned, departure: "17:06" } },
      { ...valid, rulesVersion: "2" },
      { ...valid, certainty: undefined },
    ]) {
      await assert.rejects(claim([], JSON.stringify(broken)), (err) => err instanceof CliError && err.code === "invalid_check");
    }
  });
});
