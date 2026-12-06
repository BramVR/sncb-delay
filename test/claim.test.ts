import assert from "node:assert/strict";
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

describe("claim", () => {
  it("prints form values when the 60 min threshold is reached", async () => {
    const result = await claim([], await checkJson(["--delay", "S32 2567=25"]));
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
    const result = await claim(["--format", "text"], await checkJson(["--delay", "S32 2567=25"]));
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

  it("prints with a warning under --force", async () => {
    const out = (await claim(["--force"], await checkJson(["--delay", "S32 2567=15"]))).output as any;
    assert.match(out.warning, /forced/);
    assert.equal(out.form.delayMinutes, 15);
  });

  it("rejects input that is not a check result", async () => {
    await assert.rejects(claim([], '{"error":{"code":"usage"}}'), (err) => err instanceof CliError && err.code === "invalid_check");
  });

  it("rejects a check document with malformed fields", async () => {
    const valid = JSON.parse(await checkJson(["--delay", "S32 2567=25"]));
    for (const broken of [
      { ...valid, compensation: { ...valid.compensation, tracks: {} } },
      { ...valid, compensation: { ...valid.compensation, tracks: [null] } },
      { ...valid, planned: { ...valid.planned, legs: [{}] } },
    ]) {
      await assert.rejects(claim([], JSON.stringify(broken)), (err) => err instanceof CliError && err.code === "invalid_check");
    }
  });
});
