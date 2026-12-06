import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, it } from "node:test";
import { runIngest } from "../src/cli.ts";
import { CliError } from "../src/errors.ts";
import { D1_URL, monthlyUrl, POINTS_URL } from "../src/infrabel.ts";
import { readDay } from "../src/store.ts";
import { deps, fixtureFetch, infrabelFixture, type Served, tempStore } from "./helpers.ts";

const NOW = Date.parse("2026-12-06T09:00:00+01:00");
const points = readFileSync(infrabelFixture("points.json"), "utf8");
const october = readFileSync(infrabelFixture("monthly-202610.csv"), "utf8");
const d1 = readFileSync(infrabelFixture("d1.csv"), "utf8");
const HEADER = october.slice(0, october.indexOf("\n"));

function ingestDeps(served: Served = {}, now = NOW) {
  return { ...deps(), fetch: fixtureFetch({ [POINTS_URL]: { status: 200, body: points }, ...served }), now: () => now };
}

async function ingest(args: string[], d = ingestDeps()): Promise<any> {
  const result = await runIngest(args, d);
  assert.equal(result.code, 0);
  return result.output;
}

const epoch = (iso: string) => Date.parse(iso) / 1000;

function csvFile(store: string, rows: string[]): string {
  const path = join(store, "input.csv");
  writeFileSync(path, `${[HEADER, ...rows].join("\n")}\n`);
  return path;
}

// Monthly rows for train 4238 on one date: Berchem (stop), Mortsel (pass-through), Turnhout (end).
const train4238 = (date: string, number = "4238") => [
  `${date},1,${number},IC 30,SNCB/NMBS,=,=,139,ANTWERPEN-BERCHEM,27,${date},17:51:13,${date},17:52:09,${date},17:51:00,17:52:00,${date},13,9,IC 30: X -> Y,27`,
  `${date},1,${number},IC 30,SNCB/NMBS,P,D,863,MORTSEL,27,${date},17:54:31,${date},17:54:31,${date},17:55:00,17:55:00,${date},-29,-29,IC 30: X -> Y,27`,
  `${date},1,${number},IC 30,SNCB/NMBS,,,1161,TURNHOUT,,${date},18:38:29,,,${date},18:38:00,,,29,,IC 30: X -> Y,29`,
];

describe("ingest", () => {
  it("stores one day file per service date and converges when rerun", async () => {
    const store = tempStore();
    const args = ["--month", "2026-10", "--file", infrabelFixture("monthly-202610.csv"), "--store", store];
    const first = await ingest(args);

    assert.equal(first.schema, "sncb-delay/ingest@1");
    assert.equal(first.dataset, "Data_raw_punctuality_202610.csv");
    assert.equal(first.url, monthlyUrl("2026-10"));
    assert.deepEqual(first.points, { count: JSON.parse(points).length, fetched: true });
    assert.deepEqual(first.days.map((d: any) => [d.date, d.written]), [
      ["2026-10-05", true],
      ["2026-10-06", true],
      ["2026-10-07", true],
      ["2026-10-10", true],
      ["2026-10-15", true],
    ]);
    assert.match(first.attribution.license, /^CC0 1\.0/);

    const day = (await readDay(store, "2026-10-15"))!;
    assert.equal(day.license, "CC0 1.0");
    const s32 = day.trains.find((t) => t.number === "2567")!;
    assert.equal(s32.relation, "S32-2");
    assert.deepEqual(s32.stops.find((s) => s.ptcar === 139), {
      ptcar: 139,
      plannedArr: epoch("2026-10-15T17:42:00+02:00"),
      plannedDep: epoch("2026-10-15T17:43:00+02:00"),
      actualArr: epoch("2026-10-15T17:49:21+02:00"),
      actualDep: epoch("2026-10-15T17:50:20+02:00"),
    });
    const ic = day.trains.find((t) => t.number === "4238")!;
    assert.ok(!ic.stops.some((s) => s.ptcar === 863), "IC 4238 passes Mortsel without stopping");

    const second = await ingest(args, ingestDeps({}, NOW + 3_600_000));
    assert.equal(second.points.fetched, false);
    const again = (await readDay(store, "2026-10-15"))!;
    assert.notEqual(again.ingestedAt, day.ingestedAt);
    assert.deepEqual({ ...again, ingestedAt: "" }, { ...day, ingestedAt: "" });
  });

  it("streams a download into the same day files as --file", async () => {
    const fromFile = tempStore();
    const fromDownload = tempStore();
    await ingest(["--month", "2026-10", "--file", infrabelFixture("monthly-202610.csv"), "--store", fromFile]);
    const d = ingestDeps({ [monthlyUrl("2026-10")]: { status: 200, body: october } });
    const out = await ingest(["--month", "2026-10", "--store", fromDownload], d);

    assert.equal(out.file, undefined);
    for (const date of ["2026-10-05", "2026-10-15"]) {
      assert.deepEqual((await readDay(fromDownload, date))!.trains, (await readDay(fromFile, date))!.trains);
    }
    assert.ok(d.fetch.calls.every((c) => /^sncb-delay\/\S+ \(\+https:\/\/github\.com\/BramVR\/sncb-delay\)$/.test(c.userAgent!)));
  });

  it("reports an unpublished month with its expected publication date", async () => {
    const d = ingestDeps({ [monthlyUrl("2026-12")]: { status: 404 } });
    await assert.rejects(runIngest(["--month", "2026-12", "--store", tempStore()], d), (err) => {
      assert.ok(err instanceof CliError);
      assert.equal(err.code, "not_published");
      assert.equal(err.exitCode, 1);
      assert.equal(err.details!.expectedPublication, "2027-01-05");
      assert.ok((err.details!.nextSteps as string[]).some((s) => s.includes("ingest --yesterday")));
      return true;
    });
  });

  it("lets a monthly file supersede D-1 data, and never the reverse", async () => {
    const store = tempStore();
    const d = ingestDeps({ [D1_URL]: { status: 200, body: d1 } });
    const daily = await ingest(["--yesterday", "--store", store], d);
    assert.equal(daily.dataset, "ruwe-gegevens-van-stiptheid-d-1");
    assert.deepEqual(daily.days.map((x: any) => [x.date, x.written]), [["2026-12-05", true]]);
    assert.ok(daily.notes.some((n: string) => n.includes("inferred")));
    const inferred = (await readDay(store, "2026-12-05"))!;
    const ic = inferred.trains.find((t) => t.number === "4238")!;
    assert.ok(ic.stops.some((s) => s.ptcar === 139) && ic.stops.some((s) => s.ptcar === 1161));
    assert.ok(!ic.stops.some((s) => s.ptcar === 863), "D-1 heuristic drops the Mortsel pass-through");

    await ingest(["--month", "2026-12", "--file", csvFile(store, train4238("05DEC2026")), "--store", store], d);
    const monthly = (await readDay(store, "2026-12-05"))!;
    assert.equal(monthly.dataset, "Data_raw_punctuality_202612.csv");
    assert.deepEqual(monthly.trains.map((t) => t.number), ["4238"]);

    const again = await ingest(["--yesterday", "--store", store], d);
    assert.equal(again.days[0].written, false);
    assert.match(again.days[0].skipped, /monthly data/);
    assert.deepEqual(await readDay(store, "2026-12-05"), monthly);
  });

  it("merges a service date that comes back after it was flushed", async () => {
    const store = tempStore();
    const rows = [...train4238("01DEC2026", "1"), ...train4238("02DEC2026", "2"), ...train4238("01DEC2026", "3")];
    const out = await ingest(["--month", "2026-12", "--file", csvFile(store, rows), "--store", store]);
    assert.deepEqual(out.days.map((x: any) => [x.date, x.trains, x.stops]), [
      ["2026-12-01", 2, 4],
      ["2026-12-02", 1, 2],
    ]);
    assert.deepEqual((await readDay(store, "2026-12-01"))!.trains.map((t) => t.number), ["1", "3"]);
  });

  it("refuses rows outside --month, an unreadable --file and a directory", async () => {
    const store = tempStore();
    await assert.rejects(
      runIngest(["--month", "2026-11", "--file", infrabelFixture("monthly-202610.csv"), "--store", store], ingestDeps()),
      (err: unknown) => err instanceof CliError && err.code === "invalid_data",
    );
    await assert.rejects(
      runIngest(["--month", "2026-10", "--file", join(store, "missing.csv"), "--store", store], ingestDeps()),
      (err: unknown) => err instanceof CliError && err.code === "input_error",
    );
    await assert.rejects(
      runIngest(["--month", "2026-10", "--file", store, "--store", store], ingestDeps()),
      (err: unknown) => err instanceof CliError && err.code === "input_error" && /is not a file/.test(err.message),
    );
    await assert.rejects(runIngest(["--store", store], ingestDeps()), (err: unknown) => err instanceof CliError && err.code === "usage");
  });
});
