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
    ]) {
      await assert.rejects(claim([], JSON.stringify(broken)), (err) => err instanceof CliError && err.code === "invalid_check");
    }
  });
});
