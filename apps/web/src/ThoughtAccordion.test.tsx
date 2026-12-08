import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { ThoughtAccordion, demuxStreamingThought } from "./ThoughtAccordion";

describe("ThoughtAccordion", () => {
  it("renders null when no thought is provided and not streaming", () => {
    const { container } = render(<ThoughtAccordion thought="" isStreaming={false} />);
    expect(container.firstChild).toBeNull();
  });

  it("renders a live, expanded streaming indicator when isStreaming is true without thought yet", () => {
    render(<ThoughtAccordion isStreaming={true} />);
    expect(screen.getByText("Thinking")).toBeDefined();
    const trigger = screen.getByRole("button", { name: /Thinking/i });
    // While reasoning streams the panel is busy and expanded (the trace shows live, not a collapsed trigger).
    expect(trigger.getAttribute("aria-busy")).toBe("true");
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
  });

  it("streams the trace expanded while thinking, then auto-collapses when thinking ends", () => {
    const thought = "Checking the fuse rating against the manual.";
    const { rerender } = render(<ThoughtAccordion thought={thought} isStreaming={true} />);
    // Live phase: expanded, titled "Thinking", trace visible, no copy button yet.
    expect(screen.getByText("Thinking")).toBeDefined();
    const region = screen.getByRole("region", { name: /Model reasoning trace/i });
    expect(region.textContent).toContain("Checking the fuse rating");
    expect(screen.queryByRole("button", { name: /Copy reasoning/i })).toBeNull();

    // Thinking ends → auto-collapse to a "Reasoning process" trigger, trace hidden until reopened.
    rerender(<ThoughtAccordion thought={thought} isStreaming={false} />);
    expect(screen.getByText("Reasoning process")).toBeDefined();
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("renders collapsed trigger with word count when thought is present", () => {
    const thought = "Step 1: Check voltage.\nStep 2: Inspect fuse.";
    render(<ThoughtAccordion thought={thought} isStreaming={false} />);

    expect(screen.getByText("Reasoning process")).toBeDefined();
    expect(screen.getByText(/8\s+words/i)).toBeDefined();
    // Content should not be visible initially
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("toggles open and displays reasoning trace on click", () => {
    const thought = "Step 1: Check voltage.\nStep 2: Inspect fuse.";
    render(<ThoughtAccordion thought={thought} isStreaming={false} />);

    const trigger = screen.getByRole("button", { name: /Reasoning process/i });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");

    fireEvent.click(trigger);
    expect(trigger.getAttribute("aria-expanded")).toBe("true");

    const region = screen.getByRole("region", { name: /Model reasoning trace/i });
    expect(region).toBeDefined();
    expect(region.textContent).toContain("Step 1: Check voltage.");

    // Click again to collapse
    fireEvent.click(trigger);
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("invokes onCopy callback when copy button is clicked", () => {
    const onCopy = vi.fn();
    const thought = "Detailed verification trace.";
    render(<ThoughtAccordion thought={thought} onCopy={onCopy} isStreaming={false} />);

    // Open accordion
    const trigger = screen.getByRole("button", { name: /Reasoning process/i });
    fireEvent.click(trigger);

    // Click copy button
    const copyBtn = screen.getByRole("button", { name: /Copy reasoning/i });
    fireEvent.click(copyBtn);

    expect(onCopy).toHaveBeenCalledTimes(1);
    expect(onCopy).toHaveBeenCalledWith("Detailed verification trace.");
    expect(screen.getByText("Copied")).toBeDefined();
  });

  it("gives each instance a unique panel id (no duplicate DOM ids across accordions)", () => {
    render(
      <>
        <ThoughtAccordion thought="First reasoning trace." isStreaming={false} />
        <ThoughtAccordion thought="Second reasoning trace." isStreaming={false} />
      </>
    );

    const triggers = screen.getAllByRole("button", { name: /Reasoning process/i });
    expect(triggers).toHaveLength(2);

    const idA = triggers[0].getAttribute("aria-controls");
    const idB = triggers[1].getAttribute("aria-controls");
    expect(idA).toBeTruthy();
    expect(idB).toBeTruthy();
    // The old static id="thought-content" made these collide across every assistant message.
    expect(idA).not.toBe(idB);

    // Each trigger's aria-controls resolves to its own rendered panel once opened.
    fireEvent.click(triggers[0]);
    fireEvent.click(triggers[1]);
    expect(document.getElementById(idA!)).not.toBeNull();
    expect(document.getElementById(idB!)).not.toBeNull();
  });
});

describe("demuxStreamingThought", () => {
  it("returns text unmodified when no think tags are present", () => {
    const res = demuxStreamingThought("Plain answer text without thoughts.");
    expect(res).toEqual({ text: "Plain answer text without thoughts." });
  });

  it("extracts thought from unclosed streaming <think> tag while keeping prose empty", () => {
    const res = demuxStreamingThought("<think>Checking the schematics for fuse F1");
    expect(res).toEqual({
      thought: "Checking the schematics for fuse F1",
      text: ""
    });
  });

  it("extracts thought and separates completed prose when </think> arrives", () => {
    const res = demuxStreamingThought("<think>Checking fuse F1</think>\n\nFuse F1 is located on the power board.");
    expect(res).toEqual({
      thought: "Checking fuse F1",
      text: "Fuse F1 is located on the power board."
    });
  });

  it("handles case-insensitive <THOUGHT> tags", () => {
    const res = demuxStreamingThought("<THOUGHT>Internal reasoning</THOUGHT>Final output.");
    expect(res).toEqual({
      thought: "Internal reasoning",
      text: "Final output."
    });
  });

  it("tolerates text before the <think> tag", () => {
    const res = demuxStreamingThought("Preamble <think>Internal reasoning</think> Postscript.");
    expect(res).toEqual({
      thought: "Internal reasoning",
      text: "Preamble Postscript."
    });
  });

  it("never leaks a split <think> tag into text as it accumulates across chunks", () => {
    // Simulate the stream handler re-running demux on the GROWING buffer, one token at a time. The
    // opening tag arrives in pieces ("<" → "<thi" → "<think" → "<think>"); none of those partial
    // fragments may surface as answer prose, or they flash on screen mid-stream.
    const chunks = ["Fuse F1 ", "<", "thi", "nk", ">", "checking F1", "</think>", " F1 sits on the board."];
    let raw = "";
    for (const chunk of chunks) {
      raw += chunk;
      const { text } = demuxStreamingThought(raw);
      expect(text).not.toContain("<");
      expect(text).not.toMatch(/thi(?:nk)?$/i); // no dangling "thi"/"think" word fragment either
    }
    // Once the block closes, the prose is whole and the reasoning is captured.
    expect(demuxStreamingThought(raw)).toEqual({
      thought: "checking F1",
      text: "Fuse F1 F1 sits on the board."
    });
  });

  it("strips ALL complete blocks for multiple sequential tags, not just the first", () => {
    // The old implementation cut on the FIRST </think>, leaking the second block's tags into text.
    const res = demuxStreamingThought("<think>a</think>mid<think>b</think>end");
    expect(res.text).not.toContain("<");
    expect(res.text).toBe("mid end");
    expect(res.thought).toBe("a\nb");

    // Mixed <think>/<thought> pairs in sequence are all consumed; no fragment survives in the answer.
    const mixed = demuxStreamingThought("one <think>r1</think> two <thought>r2</thought> three");
    expect(mixed.text).toBe("one two three");
    expect(mixed.thought).toBe("r1\nr2");
  });
});
