// The progress parser. It reads the ingest CLI's own "[i/total] message" stderr prefix
// (services/ingest/src/patronus_ingest/pipeline.py:191), which is the only determinate signal available —
// the status endpoint reports a state and a final summary and carries no live counters.
//
// Every rejection below renders as an INDETERMINATE bar. That is the point: a guessed percentage from a log
// format that changed is worse than no percentage, because it looks authoritative.
import { describe, expect, it } from "vitest";

import { reingestProgress } from "./AdminSurface";

describe("reingestProgress", () => {
  it("reads the worker's own progress prefix", () => {
    expect(reingestProgress("[12/293] cleaning Arbor Aspen manual.pdf")).toEqual({
      done: 12, total: 293, message: "cleaning Arbor Aspen manual.pdf"
    });
  });

  it("handles the boundaries of a real run", () => {
    expect(reingestProgress("[1/1] only document")).toEqual({ done: 1, total: 1, message: "only document" });
    expect(reingestProgress("[293/293] done")).toEqual({ done: 293, total: 293, message: "done" });
    // Zero done is legitimate and must not be mistaken for "no progress information".
    expect(reingestProgress("[0/293] starting")).toEqual({ done: 0, total: 293, message: "starting" });
  });

  it("tolerates surrounding whitespace and an empty message", () => {
    expect(reingestProgress("  [5/9]  ")).toEqual({ done: 5, total: 9, message: "" });
  });

  for (const line of [
    "",
    "   ",
    "ingest: wrote 51 chunks",             // an ordinary log line
    "[12/293",                              // truncated
    "12/293] x",                            // no opening bracket
    "[a/b] x",                              // not numbers
    "[12/0] x",                             // a zero total would render NaN%
    "[-1/10] x",                            // negative
    "[400/293] x",                          // past the end — a bar beyond full
    "prefix [12/293] x",                    // the counter must START the line, or any text could match
  ]) {
    it(`refuses ${JSON.stringify(line)} rather than guessing`, () => {
      expect(reingestProgress(line)).toBeNull();
    });
  }

  // A huge but legitimate corpus must still parse: the cap is the format, not the size.
  it("parses a large corpus", () => {
    expect(reingestProgress("[1999/200000] x")).toEqual({ done: 1999, total: 200000, message: "x" });
  });
});
