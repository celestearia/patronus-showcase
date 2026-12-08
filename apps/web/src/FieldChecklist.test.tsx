import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { StepCheckbox, ProcedureProgressBar } from "./FieldChecklist";
import { renderAnswerBlocks } from "./ThreadView";
import type { StructuredAnswerBlock } from "./types";

describe("FieldChecklist", () => {
  it("renders StepCheckbox with proper accessible roles and states", () => {
    const onToggle = vi.fn();
    const { rerender } = render(
      <StepCheckbox
        stepIndex={0}
        isCompleted={false}
        onToggle={onToggle}
      />
    );

    const checkbox = screen.getByRole("checkbox", { name: "Step 1 completed" });
    expect(checkbox).toBeDefined();
    expect(checkbox.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(checkbox);
    expect(onToggle).toHaveBeenCalled();

    rerender(
      <StepCheckbox
        stepIndex={0}
        isCompleted={true}
        onToggle={onToggle}
      />
    );
    expect(checkbox.getAttribute("aria-checked")).toBe("true");
  });

  it("renders ProcedureProgressBar when total steps >= 2", () => {
    const { rerender } = render(
      <ProcedureProgressBar completed={1} total={4} />
    );

    const progress = screen.getByRole("progressbar", { name: "Procedure checklist progress" });
    expect(progress).toBeDefined();
    expect(progress.getAttribute("aria-valuenow")).toBe("1");
    expect(progress.getAttribute("aria-valuemax")).toBe("4");
    expect(screen.getByText("1 of 4 completed (25%)")).toBeDefined();

    rerender(<ProcedureProgressBar completed={0} total={1} />);
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("integrates into renderAnswerBlocks with interactive toggle and progress", () => {
    const blocks: StructuredAnswerBlock[] = [
      { type: "summary", text: "Follow procedure carefully." },
      { type: "step", title: "Step 1", text: "Power down equipment." },
      { type: "step", title: "Step 2", text: "Loosen retaining screws." }
    ];

    const onToggleStep = vi.fn();
    const completedSteps: Record<string, boolean> = {
      "v1:step:0": true
    };

    render(
      <div>
        {renderAnswerBlocks(
          blocks,
          [],
          () => {},
          [],
          "v1",
          completedSteps,
          onToggleStep
        )}
      </div>
    );

    expect(screen.getByRole("progressbar")).toBeDefined();
    expect(screen.getByText("1 of 2 completed (50%)")).toBeDefined();

    const checkboxes = screen.getAllByRole("checkbox");
    expect(checkboxes).toHaveLength(2);
    expect(checkboxes[0].getAttribute("aria-checked")).toBe("true");
    expect(checkboxes[1].getAttribute("aria-checked")).toBe("false");

    fireEvent.click(checkboxes[1]);
    expect(onToggleStep).toHaveBeenCalledWith("v1:step:1");
  });

  it("renders a lone step as prose, not a single-item checklist that restates the answer", () => {
    const blocks: StructuredAnswerBlock[] = [
      { type: "summary", text: "Yes, cooling the sample reduces displacement." },
      { type: "step", text: "Cool the sample, per the guidance for these protocols." }
    ];

    const { container } = render(
      <div>{renderAnswerBlocks(blocks, [], () => {}, [], "v1", {}, vi.fn())}</div>
    );

    // A single step is demoted to a text block — no numbered step, no checkbox, no progress bar.
    expect(container.querySelector(".answer-block.step")).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(screen.queryByRole("progressbar")).toBeNull();
    // …but its content is still shown (as prose, not dropped).
    expect(screen.getByText(/Cool the sample/)).toBeDefined();
  });

  it("renders interactive steps with a single number and the ticker to the left of it", () => {
    const blocks: StructuredAnswerBlock[] = [
      { type: "step", text: "Power down the equipment." },
      { type: "step", text: "Loosen the retaining screws." }
    ];

    const { container } = render(
      <div>{renderAnswerBlocks(blocks, [], () => {}, [], "v1", {}, vi.fn())}</div>
    );

    const steps = container.querySelectorAll(".answer-block.step.has-check");
    expect(steps).toHaveLength(2);
    // The redundant second number is gone — the only number is the CSS-generated ::before badge.
    expect(container.querySelector(".step-check-num")).toBeNull();
    // The ticker precedes the body in the DOM (CSS `order` places it left of the number badge between them).
    const checkbox = steps[0].querySelector(".step-check-btn");
    const body = steps[0].querySelector(".step-body-wrap");
    expect(checkbox).not.toBeNull();
    expect(body).not.toBeNull();
    expect(checkbox!.compareDocumentPosition(body!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });
});
