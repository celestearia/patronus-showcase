import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { buildRichEmailHtml, DraftEmailCard } from "./DraftEmailCard";

const SOURCE = "Subject: Case 00003398 resolved\n\nHi there,\n\nYour Aspen is fixed.\n\nRegards,\nMika";

describe("DraftEmailCard", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("buildRichEmailHtml embeds each referenced figure inline as a base64 data URI", async () => {
    // FileReader→dataURL is a browser API (the E2E covers the real chain); here we mock it so the BUILDING
    // logic (fetch the asset, embed it at the marker, escape the text) is asserted deterministically.
    class FakeFileReader {
      result: string | null = null;
      onloadend: (() => void) | null = null;
      onerror: (() => void) | null = null;
      readAsDataURL() {
        this.result = "data:image/png;base64,ABC123==";
        this.onloadend?.();
      }
    }
    vi.stubGlobal("FileReader", FakeFileReader);
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve({ ok: true, blob: () => Promise.resolve(new Blob()) })));
    const byLabel = new Map([["Figure 1", { label: "Figure 1", image: "step1.png", caption: "step one" }]]);
    const html = await buildRichEmailHtml("Clock", "Open System > Time [Figure 1] then set it.", byLabel);
    expect(html).toContain("Subject: Clock");
    expect(html).toContain('<img src="data:image/png;base64,ABC123=="'); // the image is EMBEDDED, not a URL
    expect(html).not.toContain("[Figure 1]"); // marker replaced by the image
    expect(html).toContain("Open System &gt; Time"); // body text HTML-escaped
  });

  it("parses the Subject line and shows the body in the preview (Subject line dropped from the body)", () => {
    render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} />);
    expect((screen.getByLabelText("Subject") as HTMLInputElement).value).toBe("Case 00003398 resolved");
    const preview = screen.getByLabelText("Message preview");
    expect(preview.textContent).toContain("Your Aspen is fixed.");
    expect(preview.textContent).not.toContain("Subject:");
  });

  it("falls back to an empty subject + whole text as body when there is no Subject line", () => {
    render(<DraftEmailCard sourceText={"Just a body, no subject."} versionId="v1" onCopy={vi.fn()} />);
    expect((screen.getByLabelText("Subject") as HTMLInputElement).value).toBe("");
    expect(screen.getByLabelText("Message preview").textContent).toBe("Just a body, no subject.");
  });

  it("toggles between the inline preview and an editable raw textarea", () => {
    render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} />);
    expect(screen.queryByLabelText("Message")).toBeNull(); // default: preview, no textarea
    expect(screen.getByLabelText("Message preview")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    const textarea = screen.getByLabelText("Message") as HTMLTextAreaElement;
    expect(textarea.value).toContain("Your Aspen is fixed.");
  });

  it("builds a mailto: link that reflects edits to To/Subject", () => {
    render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} />);
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "lab@customer.com" } });
    const link = screen.getByRole("link", { name: /open this draft/i }) as HTMLAnchorElement;
    expect(link.getAttribute("href")).toContain("mailto:lab%40customer.com");
    expect(link.getAttribute("href")).toContain(encodeURIComponent("Case 00003398 resolved"));
  });

  it("Copy sends the formatted draft and flips the label to Copied", () => {
    const onCopy = vi.fn();
    render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={onCopy} />);
    fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    expect(onCopy).toHaveBeenCalledWith("Subject: Case 00003398 resolved\n\nHi there,\n\nYour Aspen is fixed.\n\nRegards,\nMika");
    expect(screen.getByRole("button", { name: /copied/i })).toBeTruthy();
  });

  it("shows Regenerate only when a handler is provided, and calls it", () => {
    const { rerender } = render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} />);
    expect(screen.queryByRole("button", { name: /regenerate/i })).toBeNull();
    const onRegenerate = vi.fn();
    rerender(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} onRegenerate={onRegenerate} />);
    fireEvent.click(screen.getByRole("button", { name: /regenerate/i }));
    expect(onRegenerate).toHaveBeenCalledOnce();
  });

  it("re-seeds Subject/body when the version changes (Regenerate) but keeps the edited recipient", () => {
    const { rerender } = render(<DraftEmailCard sourceText={SOURCE} versionId="v1" onCopy={vi.fn()} />);
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "keep@me.com" } });
    rerender(<DraftEmailCard sourceText={"Subject: New take\n\nDifferent body."} versionId="v2" onCopy={vi.fn()} />);
    expect((screen.getByLabelText("Subject") as HTMLInputElement).value).toBe("New take");
    expect(screen.getByLabelText("Message preview").textContent).toBe("Different body.");
    expect((screen.getByLabelText("To") as HTMLInputElement).value).toBe("keep@me.com");
  });

  it("renders a referenced [Figure N] inline in the preview and keeps unreferenced figures as attachments", () => {
    const figures = [
      { label: "Figure 1", image: "step 1.png", caption: "Step 1 configure time" },
      { label: "Figure 2", image: "step2.png", caption: "Step 2 adjust time" },
    ];
    const source = "Subject: How to set the clock\n\nOpen System > Time [Figure 1] and set it.";
    render(<DraftEmailCard sourceText={source} versionId="v1" figures={figures} onCopy={vi.fn()} />);

    // Figure 1 is referenced -> rendered inline in the preview, its marker token gone from the text.
    const preview = screen.getByLabelText("Message preview");
    expect(preview.querySelector("img")?.getAttribute("src")).toBe("/api/asset?name=step%201.png");
    expect(preview.textContent).not.toContain("[Figure 1]");

    // Figure 2 is NOT referenced -> the "Also available" attachment strip.
    expect(screen.getByText(/Also available/)).toBeInTheDocument();
    const step2 = screen.getAllByRole("img").filter((img) => img.getAttribute("src") === "/api/asset?name=step2.png");
    expect(step2).toHaveLength(1);
  });

  it("opens the enlarge lightbox when an 'Also available' figure is clicked (regression: bare non-clickable img)", () => {
    const figures = [
      { label: "Figure 1", image: "step1.png", caption: "Step 1" }, // referenced -> inline
      { label: "Figure 2", image: "step2.png", caption: "Step 2 adjust time" }, // unreferenced -> Also available
    ];
    const source = "Subject: Clock\n\nOpen System > Time [Figure 1] and set it.";
    render(<DraftEmailCard sourceText={source} versionId="v1" figures={figures} onCopy={vi.fn()} />);
    expect(screen.queryByRole("dialog")).toBeNull();
    // Both the inline figure and the "Also available" one are now click-to-enlarge buttons.
    fireEvent.click(screen.getByRole("button", { name: /Enlarge Figure 2/i }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("strips [Figure N] markers from the copied and mailto text", () => {
    const onCopy = vi.fn();
    const figures = [{ label: "Figure 1", image: "step1.png", caption: "Step 1" }];
    const source = "Subject: Clock\n\nOpen System > Time [Figure 1] and set it.";
    render(<DraftEmailCard sourceText={source} versionId="v1" figures={figures} onCopy={onCopy} />);
    fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    expect(onCopy).toHaveBeenCalledWith("Subject: Clock\n\nOpen System > Time and set it.");
    const link = screen.getByRole("link", { name: /open this draft/i }) as HTMLAnchorElement;
    expect(link.getAttribute("href")).not.toContain("Figure");
  });

  it("pulls a period after the marker onto the pre-image text (no orphaned punctuation)", () => {
    const figures = [{ label: "Figure 1", image: "s.png", caption: "settings" }];
    render(<DraftEmailCard sourceText={"Subject: X\n\nOpen the window [Figure 1]. Next step."} versionId="v1" figures={figures} onCopy={vi.fn()} />);
    const preview = screen.getByLabelText("Message preview");
    const spans = [...preview.querySelectorAll("span")].map((span) => span.textContent);
    expect(spans[0]).toBe("Open the window."); // the period joined the text, it does not orphan after the image
    expect(preview.querySelector("img")).toBeTruthy();
    expect(preview.textContent).toContain("Open the window. Next step.");
  });

  it("shows no attachment strip when there are no figures", () => {
    render(<DraftEmailCard sourceText={SOURCE} versionId="v1" figures={[]} onCopy={vi.fn()} />);
    expect(screen.queryByText(/Also available/)).toBeNull();
    expect(screen.queryAllByRole("img")).toHaveLength(0);
  });
});
