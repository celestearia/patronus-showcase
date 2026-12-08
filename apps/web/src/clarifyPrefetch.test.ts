import { describe, it, expect, vi } from "vitest";
import { createClarifyPrefetch, PREFETCH_DISPOSED } from "./clarifyPrefetch";

// A controllable fetcher: every call parks until the test resolves/rejects it, and records the abort signal.
// This lets us drive the serial runner deterministically and assert ordering, pre-emption, and abort.
function makeFetcher() {
  const calls: Array<{ option: string; signal: AbortSignal; resolve: (v: string) => void; reject: (e: unknown) => void }> = [];
  const fetchOne = (option: string, signal: AbortSignal) =>
    new Promise<string>((resolve, reject) => {
      calls.push({ option, signal, resolve, reject });
    });
  const started = () => calls.map((c) => c.option);
  const find = (option: string) => calls.find((c) => c.option === option);
  return { calls, fetchOne, started, find };
}

// Drain microtasks by crossing a macrotask boundary — guarantees every .then in the runner chain has run.
const flush = () => new Promise((r) => setTimeout(r, 0));
// Simulate what a real aborted fetch() does: reject with an AbortError once its signal is aborted.
const abortError = () => new DOMException("aborted", "AbortError");

describe("createClarifyPrefetch", () => {
  it("fetches options one at a time in relevance order (single GPU serialisation)", async () => {
    const f = makeFetcher();
    createClarifyPrefetch({ options: ["A", "B", "C"], fetchOne: f.fetchOne });
    await flush();
    expect(f.started()).toEqual(["A"]); // only the best match starts

    f.find("A")!.resolve("ansA");
    await flush();
    expect(f.started()).toEqual(["A", "B"]); // B starts only after A finishes — never two at once

    f.find("B")!.resolve("ansB");
    await flush();
    expect(f.started()).toEqual(["A", "B", "C"]);
  });

  it("get() reads a ready answer synchronously and returns undefined otherwise", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B"], fetchOne: f.fetchOne });
    await flush();
    expect(c.get("A")).toBeUndefined(); // still fetching
    f.find("A")!.resolve("ansA");
    await flush();
    expect(c.get("A")).toBe("ansA"); // ready -> synchronous read
    expect(c.get("B")).toBeUndefined();
    c.dispose();
    expect(c.get("A")).toBeUndefined(); // buffers cleared on dispose
  });

  it("a ready pick resolves instantly and starts no further fetches", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B", "C"], fetchOne: f.fetchOne });
    await flush();
    f.find("A")!.resolve("ansA");
    await flush();
    expect(c.ready("A")).toBe(true);
    expect(c.status("B")).toBe("fetching");

    const v = await c.pick("A");
    expect(v).toBe("ansA");
    await flush();
    // Once a pick is made, remaining speculation is abandoned: B stays the only other started, C never starts.
    expect(f.started()).toEqual(["A", "B"]);
  });

  it("a pick before its answer is ready pre-empts the in-flight option and resolves when its own fetch lands", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B", "C"], fetchOne: f.fetchOne });
    await flush();
    f.find("A")!.resolve("ansA");
    await flush();
    expect(c.status("B")).toBe("fetching"); // B is mid-flight

    const picked = c.pick("C"); // pick the least match while B runs
    expect(f.find("B")!.signal.aborted).toBe(true); // B is pre-empted immediately
    f.find("B")!.reject(abortError()); // the aborted fetch rejects, as a real one would
    await flush();

    expect(c.status("C")).toBe("fetching"); // the runner turned to C
    expect(c.status("B")).not.toBe("error"); // an aborted-for-pre-emption option is NOT an error
    f.find("C")!.resolve("ansC");
    expect(await picked).toBe("ansC");
  });

  it("picking the option that is already in flight waits for it without aborting", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B"], fetchOne: f.fetchOne });
    await flush();
    expect(c.status("A")).toBe("fetching");

    const picked = c.pick("A"); // pick the one currently generating
    expect(f.find("A")!.signal.aborted).toBe(false); // no abort — let it finish
    f.find("A")!.resolve("ansA");
    expect(await picked).toBe("ansA");
  });

  it("picking when nothing is in flight starts the picked option's fetch", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B", "C"], fetchOne: f.fetchOne });
    await flush();
    // Let the whole queue drain so no fetch is in flight.
    f.find("A")!.resolve("a");
    await flush();
    f.find("B")!.resolve("b");
    await flush();
    f.find("C")!.resolve("c");
    await flush();
    // All ready now; pick B — instant.
    expect(await c.pick("B")).toBe("b");
  });

  it("surfaces a speculation error and rejects a pick of the errored option", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B"], fetchOne: f.fetchOne });
    await flush();
    f.find("A")!.reject(new Error("gateway 500")); // a real failure, not an abort
    await flush();
    expect(c.status("A")).toBe("error");
    expect(c.status("B")).toBe("fetching"); // the runner still advances past a failed option

    await expect(c.pick("A")).rejects.toThrow("prefetch failed");
  });

  it("dispose aborts the in-flight fetch and rejects a pending pick with the disposed sentinel", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A", "B"], fetchOne: f.fetchOne });
    await flush();
    // Pick B (not ready) so there is a pending pick promise, then dispose.
    const picked = c.pick("B");
    c.dispose();
    expect(f.find("A")!.signal.aborted).toBe(true); // in-flight A aborted
    await expect(picked).rejects.toBe(PREFETCH_DISPOSED);
    // A late resolve after dispose must not throw or resurrect state.
    expect(() => f.find("A")!.resolve("late")).not.toThrow();
    await flush();
    expect(c.ready("A")).toBe(false);
  });

  it("pick after dispose rejects immediately", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: ["A"], fetchOne: f.fetchOne });
    c.dispose();
    await expect(c.pick("A")).rejects.toBe(PREFETCH_DISPOSED);
  });

  it("empty option list is inert and safe to dispose", async () => {
    const f = makeFetcher();
    const c = createClarifyPrefetch({ options: [], fetchOne: f.fetchOne });
    await flush();
    expect(f.started()).toEqual([]);
    expect(() => c.dispose()).not.toThrow();
    expect(c.status("anything")).toBe("queued");
  });

  it("fires onChange on every status transition", async () => {
    const f = makeFetcher();
    const onChange = vi.fn();
    const c = createClarifyPrefetch({ options: ["A", "B"], fetchOne: f.fetchOne, onChange });
    await flush();
    expect(onChange).toHaveBeenCalled(); // queued -> fetching(A)
    const before = onChange.mock.calls.length;
    f.find("A")!.resolve("a");
    await flush();
    expect(onChange.mock.calls.length).toBeGreaterThan(before); // ready(A) + fetching(B)
    c.dispose();
  });
});
