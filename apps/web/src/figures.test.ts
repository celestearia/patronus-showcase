import { describe, expect, it } from "vitest";

import { anchorFiguresByCaption, extractFigureMarkers, shortCaption } from "./ThreadView";
import { normalizeFigures } from "./envelope";

describe("extractFigureMarkers", () => {
  it("strips a trailing [Figure N] and collects its label", () => {
    const { text, labels } = extractFigureMarkers("Right-click the clock, select Adjust date/time [Figure 2]");
    expect(text).toBe("Right-click the clock, select Adjust date/time");
    expect(labels).toEqual(["Figure 2"]);
  });

  it("collapses whitespace and fixes a space before punctuation from a mid-sentence marker", () => {
    const { text, labels } = extractFigureMarkers("Open the [Figure 1] dialog and confirm.");
    expect(text).toBe("Open the dialog and confirm.");
    expect(labels).toEqual(["Figure 1"]);
  });

  it("de-duplicates repeated labels and preserves order across multiple markers", () => {
    const { labels } = extractFigureMarkers("Do A [Figure 3] then B [Figure 1] then A again [Figure 3]");
    expect(labels).toEqual(["Figure 3", "Figure 1"]);
  });

  it("leaves text without markers untouched", () => {
    const { text, labels } = extractFigureMarkers("Plain step with no figure.");
    expect(text).toBe("Plain step with no figure.");
    expect(labels).toEqual([]);
  });

  it("does not match malformed markers", () => {
    const { text, labels } = extractFigureMarkers("See [Figure] or [Figure A] below");
    expect(labels).toEqual([]);
    expect(text).toBe("See [Figure] or [Figure A] below");
  });
});

describe("shortCaption", () => {
  it("returns short text unchanged", () => {
    expect(shortCaption("A dialog box.")).toBe("A dialog box.");
  });

  it("truncates long text at a word boundary with an ellipsis (never mid-word)", () => {
    const long = "The optics configuration dialog showing CY3 filter set with excitation and emission wavelengths";
    const out = shortCaption(long, 40);
    expect(out.endsWith("…")).toBe(true);
    expect(out.length).toBeLessThanOrEqual(41);
    // no partial word before the ellipsis: the char before "…" ends a whole word from the source
    const body = out.slice(0, -1);
    expect(long.startsWith(body)).toBe(true);
    expect(long[body.length] === " " || long[body.length] === undefined || ".,;:".includes(long[body.length])).toBe(true);
  });

  it("trims trailing punctuation before the ellipsis", () => {
    expect(shortCaption("one two three four five six.", 12)).not.toMatch(/[.,;: ]…$/);
  });
});

describe("normalizeFigures", () => {
  it("keeps well-formed figures and trims fields", () => {
    expect(
      normalizeFigures([{ label: " Figure 1 ", image: " a.png ", caption: " a diagram " }])
    ).toEqual([{ label: "Figure 1", image: "a.png", caption: "a diagram" }]);
  });

  it("drops entries missing a label or image (fail-closed)", () => {
    expect(
      normalizeFigures([
        { label: "Figure 1", image: "" },
        { label: "", image: "b.png" },
        { image: "c.png" },
        "not an object",
        { label: "Figure 2", image: "ok.png" }
      ])
    ).toEqual([{ label: "Figure 2", image: "ok.png", caption: "" }]);
  });

  it("returns [] for non-array input", () => {
    expect(normalizeFigures(null)).toEqual([]);
    expect(normalizeFigures({})).toEqual([]);
    expect(normalizeFigures(undefined)).toEqual([]);
  });
});

describe("anchorFiguresByCaption", () => {
  const fig = (label: string, caption: string) => ({ label, image: `${label}.png`, caption });

  it("anchors an untagged figure to the step whose text matches its caption", () => {
    const blocks = [
      "Navigate to the System Administration screen.",
      "Select the Time button. This will open the Windows Date and Time settings window.",
      "From there you can adjust the date, time, and time zone directly."
    ];
    const figs = [fig("Figure 1", "A screenshot of the Windows Date and Time settings window showing the clock.")];
    const anchored = anchorFiguresByCaption(blocks, figs);
    // strongest overlap is block 1 (windows/date/time/settings)
    expect(anchored.get(1)?.map((f) => f.label)).toEqual(["Figure 1"]);
    expect(anchored.has(0)).toBe(false);
    expect(anchored.has(2)).toBe(false);
  });

  it("leaves a figure unplaced (→ gallery) when no block is a confident match", () => {
    const blocks = ["Navigate to the System Administration screen.", "Confirm the change and reboot."];
    const figs = [fig("Figure 1", "A photo of the rear high-voltage capacitor bank and interlock harness.")];
    expect(anchorFiguresByCaption(blocks, figs).size).toBe(0);
  });

  it("ignores a boilerplate-only caption (all tokens stopworded)", () => {
    const blocks = ["Select the Time button to open the settings window."];
    const figs = [fig("Figure 1", "A screenshot showing the image below.")];
    expect(anchorFiguresByCaption(blocks, figs).size).toBe(0);
  });

  it("ignores an empty caption", () => {
    expect(anchorFiguresByCaption(["Open the settings window."], [fig("Figure 1", "")]).size).toBe(0);
  });

  it("picks the single best block when several overlap", () => {
    const blocks = [
      "Open the Date and Time settings.",
      "In the Windows Date and Time settings window, switch to the Internet Time tab and update now."
    ];
    const figs = [fig("Figure 1", "Windows Date and Time settings window Internet Time tab update now server.")];
    expect(anchorFiguresByCaption(blocks, figs).get(1)?.length).toBe(1);
    expect(anchorFiguresByCaption(blocks, figs).has(0)).toBe(false);
  });
});

describe("anchorFiguresByCaption — F1 scoring regression", () => {
  const fig = (label: string, caption: string) => ({ label, image: `${label}.png`, caption });

  // Regression: a rich caption sharing MANY tokens with a long verbose note block, but sharing them more
  // TIGHTLY with the concise step, must anchor to the concise step — not the note (raw-count bias) and not a
  // tiny incidental block (overlap-coefficient bias).
  it("prefers the concise step over a verbose note block that merely mentions the topic", () => {
    const blocks = [
      "Navigate to the System Administration screen.",
      "Select the Time button. This will open the Windows Date and Time settings window.",
      "ALTERNATIVE NTP Synchronization: if your instrument is connected to a network you can enable automatic " +
        "time synchronization in the Windows Date and Time settings by switching to the Internet Time tab and " +
        "pressing update now, which changes the synchronization server and reboots the clock service."
    ];
    const figs = [fig("Figure 1", "A screenshot of the Windows Date and Time settings window showing the clock.")];
    const anchored = anchorFiguresByCaption(blocks, figs);
    expect(anchored.get(1)?.map((f) => f.label)).toEqual(["Figure 1"]); // the concise step, not block 2 (verbose)
    expect(anchored.has(2)).toBe(false);
  });

  it("anchors multi-step procedural figures sequentially to their distinct steps", () => {
    const blocks = [
      "On the System Administration screen, select the Time button.",
      "The Windows Date and Time settings window will appear showing the analog clock face and time zone.",
      "In the Settings menu under General category, enable NTP Time Synchronization for automatic network sync."
    ];
    const figs = [
      fig("Figure 1", "Step 1: Select the Time button on the System Administration screen."),
      fig("Figure 2", "Step 2: Windows Date and Time settings window showing analog clock face."),
      fig("Figure 3", "Step 3: Enable NTP Time Synchronization in General Settings menu.")
    ];
    const anchored = anchorFiguresByCaption(blocks, figs);
    expect(anchored.get(0)?.map((f) => f.label)).toEqual(["Figure 1"]);
    expect(anchored.get(1)?.map((f) => f.label)).toEqual(["Figure 2"]);
    expect(anchored.get(2)?.map((f) => f.label)).toEqual(["Figure 3"]);
  });
});
