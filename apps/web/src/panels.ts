export type ViewportKind = "wide" | "compact" | "phone";

export interface PanelState {
  historyOpen: boolean;
  disclosureOpen: boolean;
  mobileSheet: "history" | "disclosure" | null;
}

export type PanelAction =
  | { type: "toggleHistory"; viewport: ViewportKind }
  | { type: "openDisclosure"; viewport: ViewportKind }
  | { type: "closeDisclosure" }
  | { type: "closeHistory" }
  | { type: "closeSheet" };

export function reducePanels(state: PanelState, action: PanelAction): PanelState {
  switch (action.type) {
    case "toggleHistory": {
      const nextOpen = !state.historyOpen;
      if (action.viewport === "phone") {
        return { ...state, historyOpen: nextOpen, mobileSheet: nextOpen ? "history" : null };
      }
      if (action.viewport === "compact" && nextOpen) {
        return { historyOpen: true, disclosureOpen: false, mobileSheet: null };
      }
      return { ...state, historyOpen: nextOpen, mobileSheet: null };
    }
    case "openDisclosure":
      if (action.viewport === "phone") {
        return { historyOpen: false, disclosureOpen: true, mobileSheet: "disclosure" };
      }
      if (action.viewport === "compact") {
        return { historyOpen: false, disclosureOpen: true, mobileSheet: null };
      }
      return { ...state, disclosureOpen: true, mobileSheet: null };
    case "closeDisclosure":
      return { ...state, disclosureOpen: false, mobileSheet: state.mobileSheet === "disclosure" ? null : state.mobileSheet };
    case "closeHistory":
      return { ...state, historyOpen: false, mobileSheet: state.mobileSheet === "history" ? null : state.mobileSheet };
    case "closeSheet":
      return { ...state, historyOpen: false, disclosureOpen: false, mobileSheet: null };
  }
}
