import { describe, expect, it } from "vitest";
import { resolveSpec, type FigureSpec } from "./figureSpecs";

// resolveSpec is the pure lookup; it must never invent a spec and must be safe on an empty/absent local map.
const MAP: Record<string, FigureSpec> = {
  "current-sensor": {
    value: "Tamura current sensor",
    source: "Arbor Current Sensor Replacement (Rev A)",
  },
};

describe("resolveSpec", () => {
  it("resolves a known alias to its grounded value + citation", () => {
    expect(resolveSpec(MAP, "current-sensor")).toEqual({
      value: "Tamura current sensor",
      source: "Arbor Current Sensor Replacement (Rev A)",
    });
  });

  it("returns undefined for an unknown alias — never a fabricated spec", () => {
    expect(resolveSpec(MAP, "cmos-battery")).toBeUndefined();
  });

  it("returns undefined for an unset alias", () => {
    expect(resolveSpec(MAP, undefined)).toBeUndefined();
  });

  it("returns undefined for an empty-string alias (no lookup of the empty key)", () => {
    expect(resolveSpec(MAP, "")).toBeUndefined();
  });

  it("returns undefined against an empty map — the fresh-clone / no-local-file case", () => {
    expect(resolveSpec({}, "current-sensor")).toBeUndefined();
  });
});
