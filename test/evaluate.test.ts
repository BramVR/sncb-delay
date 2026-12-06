import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { evaluate, type Journey, type Leg } from "../src/evaluate.ts";

const station = (name: string) => ({ id: `id:${name}`, name });
const at = (hhmm: string) => `2026-12-04T${hhmm}:00+01:00`;

function leg(train: string, from: string, dep: string, to: string, arr: string, delays: Partial<{ dep: number | null; arr: number | null; canceled: boolean }> = {}): Leg {
  const canceled = delays.canceled ?? false;
  return {
    train,
    vehicleId: train,
    from: { station: station(from), planned: at(dep), delay: delays.dep === undefined ? 0 : delays.dep, canceled },
    to: { station: station(to), planned: at(arr), delay: delays.arr === undefined ? 0 : delays.arr, canceled },
  };
}

const options = { minTransfer: 2, observedArrival: null };

function byStation(routes: Record<string, Journey[]>, asked: [string, string][] = []) {
  return async (stationId: string, searchFrom: number) => {
    asked.push([stationId, new Date(searchFrom).toISOString()]);
    return routes[stationId] ?? [];
  };
}

describe("evaluate", () => {
  it("reroutes around a canceled leg", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30"), leg("B 1", "Y", "10:40", "Z", "11:00", { canceled: true })] };
    const asked: [string, string][] = [];
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:Y": [{ legs: [leg("B 2", "Y", "11:40", "Z", "12:00", { dep: null, arr: null })] }] }, asked),
    );

    assert.deepEqual(asked[0], ["id:Y", "2026-12-04T09:02:00.000Z"]);
    assert.equal(ev.missedConnections[0]!.reason, "canceled");
    assert.equal(ev.actualArrival, at("12:00"));
    assert.equal(ev.delayMinutes, 60);
    assert.deepEqual(ev.fastestAlternative!.assumedOnTime, ["B 2"]);
  });

  it("picks the earliest arrival among catchable alternatives, skipping uncatchable ones", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 20 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const ev = await evaluate(
      planned,
      options,
      byStation({
        "id:Y": [
          { legs: [leg("C 1", "Y", "10:51", "Z", "11:05")] },
          { legs: [leg("C 2", "Y", "10:55", "Z", "11:30")] },
          { legs: [leg("C 3", "Y", "11:00", "Z", "11:20")] },
        ],
      }),
    );
    assert.deepEqual(ev.fastestAlternative!.legs.map((l) => l.train), ["C 3"]);
    assert.equal(ev.delayMinutes, 20);
  });

  it("catches an earlier train that runs late enough", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 20 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const ev = await evaluate(
      planned,
      options,
      byStation({
        "id:Y": [
          { legs: [leg("C 0", "Y", "10:45", "Z", "11:05", { dep: 10, arr: 10 })] },
          { legs: [leg("C 3", "Y", "11:00", "Z", "11:20")] },
        ],
      }),
    );
    assert.deepEqual(ev.trainsTaken, ["A 1", "C 0"]);
    assert.equal(ev.delayMinutes, 15);
  });

  it("takes a faster train with known actuals over a late but boardable one", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:X": [planned, { legs: [leg("A 2", "X", "10:30", "Z", "11:30")] }] }),
    );
    assert.deepEqual(ev.missedConnections, []);
    assert.deepEqual(ev.trainsTaken, ["A 2"]);
    assert.equal(ev.delayMinutes, 30);
    assert.equal(ev.fasterIfOnTime, null);
  });

  it("keeps the known delay when the faster train's actuals are unknown, and reports it", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:X": [planned, { legs: [leg("A 2", "X", "10:30", "Z", "11:30", { dep: null, arr: null })] }] }),
    );
    assert.deepEqual(ev.trainsTaken, ["A 1"]);
    assert.equal(ev.delayMinutes, 90);
    assert.equal(ev.fasterIfOnTime!.arrival, at("11:30"));
    assert.deepEqual(ev.fasterIfOnTime!.assumedOnTime, ["A 2"]);
  });

  it("applies the faster-alternative rule when only an observed arrival is known", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: null, arr: null })] };
    const ev = await evaluate(
      planned,
      { minTransfer: 2, observedArrival: at("12:10") },
      byStation({ "id:X": [planned, { legs: [leg("A 2", "X", "10:30", "Z", "11:30")] }] }),
    );
    assert.deepEqual(ev.trainsTaken, ["A 2"]);
    assert.equal(ev.delayMinutes, 30);
    assert.equal(ev.fasterIfOnTime, null);
  });

  it("does not assume an alternative arrives before its known late departure", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 20 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const ev = await evaluate(
      planned,
      options,
      byStation({
        "id:Y": [
          { legs: [leg("C 1", "Y", "10:45", "Z", "11:00", { dep: 60, arr: null })] },
          { legs: [leg("C 2", "Y", "11:00", "Z", "11:30")] },
        ],
      }),
    );
    assert.deepEqual(ev.trainsTaken, ["A 1", "C 2"]);
    assert.equal(ev.delayMinutes, 30);
  });

  it("keeps missed connections inside a faster route", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const viaW = { legs: [leg("D 1", "X", "10:10", "W", "10:30", { arr: 20 }), leg("D 2", "W", "10:45", "Z", "11:10")] };
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:X": [planned, viaW], "id:W": [{ legs: [leg("D 3", "W", "11:00", "Z", "11:25")] }] }),
    );
    assert.deepEqual(ev.trainsTaken, ["D 1", "D 3"]);
    assert.deepEqual(ev.missedConnections.map((m) => m.train), ["D 2"]);
    assert.equal(ev.delayMinutes, 25);
  });

  it("also searches forward from the boarding time when the lookback window is full", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 20 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const early = ["10:22", "10:26", "10:30", "10:34", "10:38"].map((dep, i) => ({ legs: [leg(`E ${i}`, "Y", dep, "Z", "11:00")] }));
    early.push({ legs: [leg("S 1", "Y", "10:53", "Z", "11:45")] });
    const ev = await evaluate(planned, options, async (station, searchFrom) => {
      if (station !== "id:Y") return [];
      return searchFrom < Date.parse(at("10:52")) ? early : [{ legs: [leg("L 1", "Y", "10:55", "Z", "11:15")] }];
    });
    assert.deepEqual(ev.trainsTaken, ["A 1", "L 1"]);
    assert.equal(ev.delayMinutes, 15);
  });

  it("reroutes around a canceled train inside a faster known route", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const viaW = { legs: [leg("D 1", "X", "10:10", "W", "10:30"), leg("D 2", "W", "10:40", "Z", "11:00", { dep: null, canceled: true })] };
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:X": [planned, viaW], "id:W": [{ legs: [leg("D 3", "W", "10:50", "Z", "11:20")] }] }),
    );
    assert.deepEqual(ev.trainsTaken, ["D 1", "D 3"]);
    assert.equal(ev.delayMinutes, 20);
  });

  it("does not count a missed train as an assumption of the route that replaced it", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const viaW = { legs: [leg("D 1", "X", "10:10", "W", "10:30", { arr: 20 }), leg("D 2", "W", "10:45", "Z", "11:05", { dep: null })] };
    const ev = await evaluate(
      planned,
      options,
      byStation({ "id:X": [planned, viaW], "id:W": [{ legs: [leg("D 3", "W", "11:00", "Z", "11:25")] }] }),
    );
    assert.deepEqual(ev.trainsTaken, ["D 1", "D 3"]);
    assert.equal(ev.delayMinutes, 25);
  });

  it("considers a route that starts on the traveller's own train and changes earlier", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 0, arr: 90 })] };
    const viaW = { legs: [leg("A 1", "X", "10:00", "W", "10:30"), leg("E 1", "W", "10:40", "Z", "11:10")] };
    const ev = await evaluate(planned, options, byStation({ "id:X": [planned, viaW] }));
    assert.deepEqual(ev.trainsTaken, ["A 1", "E 1"]);
    assert.equal(ev.delayMinutes, 10);
  });

  // Real case: 2026-09-21 Brussel-Zuid 13:13, IC 2811 then a late IC 412; staying on IC 2811 and a
  // detour that rejoins it arrive together. The traveller stays on their own train.
  it("keeps the traveller on their own train when a detour arrives no earlier", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:05"), leg("B 1", "Y", "10:20", "Z", "11:00", { arr: 60 })] };
    const detour = { legs: [leg("C 1", "X", "10:00", "W", "10:30"), leg("A 1", "W", "10:40", "Z", "11:30")] };
    const stayOn = { legs: [leg("A 1", "X", "10:00", "Z", "11:30")] };
    const ev = await evaluate(planned, options, byStation({ "id:X": [detour, stayOn] }));
    assert.deepEqual(ev.trainsTaken, ["A 1"]);
    assert.equal(ev.delayMinutes, 30);
  });

  it("prefers the copy with known actuals when both search windows return the same train", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Z", "11:00", { dep: 90, arr: 90 })] };
    const unknownCopy = { legs: [leg("A 2", "X", "10:30", "Z", "11:30", { dep: null, arr: null })] };
    const knownCopy = { legs: [leg("A 2", "X", "10:30", "Z", "11:30", { dep: 5, arr: 5 })] };
    const ev = await evaluate(planned, options, async (station, searchFrom) =>
      station !== "id:X" ? [] : searchFrom < Date.parse(at("10:00")) ? [planned, unknownCopy] : [knownCopy],
    );
    assert.deepEqual(ev.trainsTaken, ["A 2"]);
    assert.equal(ev.delayMinutes, 35);
  });

  it("times an alternative by its forecast, never as a timetable arrival", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 20 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const late = leg("C 1", "Y", "11:00", "Z", "11:30", { dep: 120, arr: 120 });
    late.from.forecast = true;
    late.to.forecast = true;
    const ev = await evaluate(planned, options, byStation({ "id:Y": [{ legs: [late] }] }));
    assert.equal(ev.actualArrival, at("13:30"));
    assert.deepEqual(ev.fastestAlternative!.assumedOnTime, ["C 1"]);
  });

  it("returns no arrival when a transfer arrival delay is unknown", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: null }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const ev = await evaluate(planned, options, async () => assert.fail("must not look for alternatives"));
    assert.equal(ev.actualArrival, null);
    assert.deepEqual(ev.unknownActuals, ["A 1"]);
  });

  it("reports the station where no alternative exists", async () => {
    const planned: Journey = { legs: [leg("A 1", "X", "10:00", "Y", "10:30", { arr: 15 }), leg("B 1", "Y", "10:40", "Z", "11:00")] };
    const ev = await evaluate(planned, options, async () => []);
    assert.equal(ev.actualArrival, null);
    assert.equal(ev.noAlternativeFrom!.name, "Y");
  });
});
