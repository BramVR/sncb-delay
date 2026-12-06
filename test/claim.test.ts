import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { describe, it } from "node:test";
import { runCheck, runClaim } from "../src/cli.ts";
import { CliError } from "../src/errors.ts";
import { ACCEPTANCE, deps } from "./helpers.ts";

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

  it("refuses a branch-era check with an Infrabel-derived itinerary and no certainty (real 2026-09-21 Brussel-Zuid -> Luik-Guillemins)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-branch-infrabel-planned.json", import.meta.url), "utf8");
    assert.deepEqual([JSON.parse(saved).planned.basis, JSON.parse(saved).certainty, JSON.parse(saved).delayMinutes], ["infrabel-planned", undefined, 60]);
    await assert.rejects(claim([], saved), (err) => {
      refusal(err);
      assert.match((err as Error).message, /not definite: the itinerary was derived from Infrabel data/);
      return true;
    });
  });

  // Both saved by 917f250's check from the real fixture rows, before the store read actual times in
  // the repeated autumn hour as missing.
  it("refuses a saved check that rests on official times in the repeated autumn hour (real S1 1974, 2026-10-25)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-917f250-s1-1974.json", import.meta.url), "utf8");
    const doc = JSON.parse(saved);
    assert.deepEqual([doc.certainty.definite, doc.actualArrival, doc.delayMinutes], [true, "2026-10-25T02:09:26+01:00", 67]);
    const why = "official times in the repeated autumn hour cannot be placed (02:55:43+02:00, 02:09:26+01:00); rerun check";
    await assert.rejects(claim([], saved), (err) => {
      refusal(err);
      assert.match((err as Error).message, new RegExp(`not definite: ${why.replace(/[()+]/g, "\\$&")}`));
      return true;
    });
    const out = (await claim(["--force"], saved)).output as any;
    assert.equal(out.warning, `forced: the result is not definite: ${why}`);

    // One evidence time is enough: the boarding time at Hove sits in the hour too.
    const [record] = doc.actuals.evidence;
    const later = "2026-10-25T03:09:26+01:00";
    const boardingOnly = { ...doc, actualArrival: later, actuals: { ...doc.actuals, evidence: [{ ...record, alighting: { ...record.alighting, actual: later } }] } };
    await assert.rejects(claim([], JSON.stringify(boardingOnly)), (err) => refusal(err) && /\(02:55:43\+02:00\); rerun check/.test((err as Error).message));
  });

  it("still claims a saved check outside the repeated hour (real 2026-10-07 Puurs -> Turnhout)", async () => {
    const saved = readFileSync(new URL("./fixtures/check-917f250-puurs-2026-10-07.json", import.meta.url), "utf8");
    assert.equal(JSON.parse(saved).actuals.evidence.length, 2);
    const out = (await claim([], saved)).output as any;
    assert.equal(out.warning, undefined);
    assert.deepEqual([out.form.trainsTaken, out.form.actualArrival, out.form.delayMinutes], [["S32 2367", "IC 4239"], "19:38", 60]);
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
      { ...valid, actuals: { evidence: [{ boarding: { actual: 5 }, alighting: null }] } },
    ]) {
      await assert.rejects(claim([], JSON.stringify(broken)), (err) => err instanceof CliError && err.code === "invalid_check");
    }
  });
});
