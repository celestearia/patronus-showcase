import { useState, useId, useRef, useEffect } from "react";
import { ChevronDown, ChevronRight, Copy, Sparkles } from "./icons";

interface ThoughtAccordionProps {
  thought?: string;
  onCopy?: (text: string) => void;
  isStreaming?: boolean;
}

// ThoughtAccordion renders the model's extracted chain-of-thought verification trace.
//
// BUSINESS PURPOSE: Gives engineers full auditability into how the model verified facts before answering,
// while keeping the main answer card uncluttered by default.
// CRITICALITY: HIGH for trust & transparency in lab-protocol guidance.
// INTERCONNECTIONS: Rendered inside AnswerCard above structured blocks. Consumes Layer 1-5 design tokens.
export function ThoughtAccordion({ thought, onCopy, isStreaming }: ThoughtAccordionProps) {
  const [isOpen, setIsOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  // Unique per-instance panel id: many accordions render at once (one per assistant message), so a
  // static id="thought-content" would collide and make every trigger's aria-controls point at the first.
  const panelId = useId();
  // Track the "Copied" reset timer so we can clear it on unmount and before re-arming on rapid clicks.
  const copyTimerRef = useRef<number | null>(null);
  const traceRef = useRef<HTMLPreElement | null>(null);
  useEffect(
    () => () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    },
    []
  );

  const cleanThought = (thought ?? "").trim();
  // Live while reasoning streams (always expanded so the trace is visible as it fills); otherwise
  // user-controlled. When thinking ends, displayOpen falls back to isOpen — false unless the reader pinned it
  // open — so the panel auto-collapses to a trigger and the answer below takes over. This is the "collapse when
  // it finishes thinking" behavior, without an effect fighting the user's toggle.
  const displayOpen = Boolean(isStreaming) || isOpen;

  // Keep the newest reasoning tokens in view while the trace streams in.
  useEffect(() => {
    if (isStreaming && traceRef.current) {
      traceRef.current.scrollTop = traceRef.current.scrollHeight;
    }
  }, [cleanThought, isStreaming]);

  // Nothing to show: no trace and not actively thinking.
  if (cleanThought === "" && !isStreaming) {
    return null;
  }

  const wordCount = cleanThought === "" ? 0 : cleanThought.split(/\s+/).filter(Boolean).length;

  const handleCopy = (e: React.MouseEvent) => {
    e.stopPropagation();
    if (onCopy) {
      onCopy(cleanThought);
    } else {
      void navigator.clipboard.writeText(cleanThought);
    }
    setCopied(true);
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => setCopied(false), 2000);
  };

  return (
    <div
      className="thought-accordion"
      data-state={displayOpen ? "open" : "collapsed"}
      data-streaming={isStreaming ? "true" : undefined}
    >
      <button
        type="button"
        className={`thought-accordion-trigger${isStreaming ? " is-streaming" : ""}`}
        // While thinking, the trace is forced open (a live stream can't be collapsed), so the trigger is a
        // status, not a toggle: guard the click and mark it aria-disabled so the affordance matches behavior.
        onClick={() => {
          if (!isStreaming) {
            setIsOpen((open) => !open);
          }
        }}
        aria-expanded={displayOpen}
        aria-disabled={isStreaming ? true : undefined}
        aria-controls={panelId}
        aria-busy={isStreaming ? true : undefined}
      >
        <span className="thought-trigger-left">
          <Sparkles size={16} className="thought-icon" />
          <span className="thought-title">{isStreaming ? "Thinking" : "Reasoning process"}</span>
          {isStreaming ? (
            <span className="thought-dots" aria-hidden="true">
              <span />
              <span />
              <span />
            </span>
          ) : (
            <span className="thought-meta-pill">{wordCount} words</span>
          )}
        </span>
        <span className="thought-trigger-right">
          {isStreaming ? null : displayOpen ? <ChevronDown size={16} /> : <ChevronRight size={16} />}
        </span>
      </button>

      <div
        className="thought-content-wrapper"
        data-state={displayOpen ? "open" : "collapsed"}
        aria-hidden={!displayOpen}
        inert={!displayOpen ? true : undefined}
      >
        <div className="thought-content-inner">
          <div id={panelId} className="thought-content" role="region" aria-label="Model reasoning trace">
            {!isStreaming && cleanThought !== "" ? (
              <div className="thought-actions">
                <button
                  type="button"
                  className="thought-copy-btn"
                  onClick={handleCopy}
                  aria-label={copied ? "Copied reasoning" : "Copy reasoning"}
                  title="Copy reasoning trace"
                >
                  <Copy size={14} />
                  <span>{copied ? "Copied" : "Copy trace"}</span>
                </button>
              </div>
            ) : null}
            <pre className="thought-trace-body" ref={traceRef}>{cleanThought || "…"}</pre>
          </div>
        </div>
      </div>
    </div>
  );
}

// demuxStreamingThought splits raw streaming text into reasoning trace and clean answer prose.
//
// BUSINESS PURPOSE: Separates internal model thought tokens from user-facing answer blocks in real-time.
// CRITICALITY: HIGH (prevents reasoning tags from polluting UI prose during generation).
// INTERCONNECTIONS: Used in App.tsx stream handler and ThoughtAccordion test suite.
// A complete opening reasoning tag (<think> / <thought>), case-insensitive.
const OPEN_TAG = /<(?:think|thought)>/i;
// A complete <think>…</think> / <thought>…</thought> pair (non-greedy, global so we can sweep all of them).
const THOUGHT_PAIR = /<(?:think|thought)>([\s\S]*?)<\/(?:think|thought)>/gi;
// A trailing, not-yet-closed tag fragment: a lone "<" (or "</"), optionally followed by a prefix of
// "think"/"thought", anchored at end, with NO closing ">". Used to withhold a tag split across chunks.
const PARTIAL_TAIL = /<\/?(?:think|thought|thoug|though|thou|thin|thi|tho|th|t)?$/i;

// Join an already-assembled answer with the next outside-of-block segment, preserving the original
// single-block spacing: trim the seam, and collapse to no gap when the segment led with a newline.
function joinAnswer(acc: string, seg: string): string {
  const left = acc.trimEnd();
  const right = seg.trimStart();
  if (!left) return right;
  if (!right) return left;
  return left + (seg.startsWith("\n") ? "" : " ") + right;
}

export function demuxStreamingThought(raw: string): { thought?: string; text: string } {
  // Fast path — no tag activity at all: return raw UNTOUCHED (preserves the exact no-tag contract,
  // including any surrounding whitespace). Anything with a complete open tag or a trailing partial
  // fragment falls through to the splitter below.
  if (!OPEN_TAG.test(raw) && !PARTIAL_TAIL.test(raw)) {
    return { text: raw };
  }

  const thoughts: string[] = [];
  let answer = "";
  let cursor = 0;

  // 1) Strip ALL complete think/thought pairs (handles multiple/sequential blocks, not just the first).
  THOUGHT_PAIR.lastIndex = 0;
  let pair: RegExpExecArray | null;
  while ((pair = THOUGHT_PAIR.exec(raw)) !== null) {
    answer = joinAnswer(answer, raw.slice(cursor, pair.index));
    thoughts.push(pair[1].trim());
    cursor = pair.index + pair[0].length;
  }

  let tail = raw.slice(cursor);
  const openInTail = tail.match(OPEN_TAG);
  if (openInTail && openInTail.index !== undefined) {
    // 2) An unclosed open tag: text before it is answer; everything after it is in-progress thought.
    answer = joinAnswer(answer, tail.slice(0, openInTail.index));
    thoughts.push(tail.slice(openInTail.index + openInTail[0].length).trim());
  } else {
    // 3) No open tag left. Withhold a trailing partial tag fragment so it can't flash as answer prose.
    const frag = tail.match(PARTIAL_TAIL);
    if (frag && frag.index !== undefined) {
      tail = tail.slice(0, frag.index);
    }
    answer = joinAnswer(answer, tail);
  }

  const thought = thoughts.join("\n").trim();
  const text = answer.trim();
  return thought ? { thought, text } : { text };
}
