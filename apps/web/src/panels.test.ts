import { describe, expect, it } from "vitest";
import { reducePanels, type PanelState } from "./panels";

describe("reducePanels", () => {
  it("keeps history and disclosure together on wide screens", () => {
    const initial: PanelState = { historyOpen: true, disclosureOpen: false, mobileSheet: null };
    const next = reducePanels(initial, { type: "openDisclosure", viewport: "wide" });
    expect(next).toMatchObject({ historyOpen: true, disclosureOpen: true, mobileSheet: null });
  });

  it("closes history when disclosure opens on compact screens", () => {
    const initial: PanelState = { historyOpen: true, disclosureOpen: false, mobileSheet: null };
    const next = reducePanels(initial, { type: "openDisclosure", viewport: "compact" });
    expect(next).toMatchObject({ historyOpen: false, disclosureOpen: true, mobileSheet: null });
  });

  it("uses one sheet at a time on phones", () => {
    const initial: PanelState = { historyOpen: true, disclosureOpen: false, mobileSheet: "history" };
    const next = reducePanels(initial, { type: "openDisclosure", viewport: "phone" });
    expect(next).toMatchObject({ historyOpen: false, disclosureOpen: true, mobileSheet: "disclosure" });
  });
});
