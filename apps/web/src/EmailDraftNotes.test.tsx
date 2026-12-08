import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderEmailDraft } from "./ThreadView";
import type { AnswerVersion } from "./types";

// THE DEFECT: the compose card builds To/Subject/Message from the FLATTENED answer, and the flattener joined
// every block — notes included. So the gateway's engineer-only notes (a deduction warning, and now the
// advisory that says an internal procedure was left in the draft) were being pasted into the bottom of the
// email body the engineer copies and sends to a customer. Notes belong beside the card, never inside it.
const version = (): AnswerVersion => ({
  id: "v1",
  text: "",
  citations: [],
  state: "ready",
  draft: true,
  structured: {
    type: "patronus_answer",
    confidence: "model_only",
    citations: [],
    blocks: [
      { type: "summary", text: "Subject: Your Aspen\n\nDear Dr Hale,\n\nThe clock battery is losing charge." },
      { type: "note", text: "Internal procedure in a customer-facing draft: it instructs the customer in work on the instrument." },
      { type: "note", text: "Deduced from the retrieved context — verify before acting." }
    ]
  }
});

describe("renderEmailDraft", () => {
  const noop = () => {};

  it("keeps every note block OUT of the drafted email body", () => {
    render(<div>{renderEmailDraft(version(), [], noop, vi.fn())}</div>);
    const preview = screen.getByLabelText("Message preview");
    expect(preview.textContent).toContain("The clock battery is losing charge.");
    expect(preview.textContent).not.toContain("Internal procedure");
    expect(preview.textContent).not.toContain("Deduced from the retrieved context");
  });

  it("still SHOWS the notes to the engineer — a hidden advisory is no advisory at all", () => {
    render(<div>{renderEmailDraft(version(), [], noop, vi.fn())}</div>);
    expect(screen.getByText(/Internal procedure in a customer-facing draft/)).toBeTruthy();
    expect(screen.getByText(/Deduced from the retrieved context/)).toBeTruthy();
  });

  it("copies the body without the notes", () => {
    const onCopy = vi.fn();
    render(<div>{renderEmailDraft(version(), [], noop, onCopy)}</div>);
    screen.getByRole("button", { name: /copy/i }).click();
    expect(onCopy).toHaveBeenCalled();
    const copied = String(onCopy.mock.calls.at(-1)?.[0] ?? "");
    expect(copied).toContain("The clock battery is losing charge.");
    expect(copied).not.toContain("Internal procedure");
  });

  it("renders a note-free draft unchanged (no empty note region)", () => {
    const v = version();
    v.structured!.blocks = [{ type: "summary", text: "Subject: Hi\n\nAll fixed." }];
    render(<div>{renderEmailDraft(v, [], noop, vi.fn())}</div>);
    expect(screen.getByLabelText("Message preview").textContent).toContain("All fixed.");
    expect(screen.queryByText(/Internal procedure/)).toBeNull();
  });
});
