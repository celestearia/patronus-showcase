// Business Purpose: Interactive step-by-step field checklist mode for procedural answers,
//   allowing field engineers to tap/check completed steps with progress tracking.
// Criticality Level: [HIGH] — direct field ergonomics and execution verification aid.
// Interconnections & Dependencies: Consumed by MessageBubbleImpl / renderAnswerBlocks
//   to render interactive step checkboxes and procedure progress.

import React from "react";
import { Check } from "./icons";

export interface ProcedureProgressBarProps {
  completed: number;
  total: number;
}

export function ProcedureProgressBar({ completed, total }: ProcedureProgressBarProps) {
  // Independent safety for this EXPORTED, separately-tested component — not dead code. It guards its own
  // contract (a 0/1-step "procedure" has nothing to chart, and total<=0 would make the percentage NaN);
  // App's renderAnswerBlocks gates at totalSteps>=2 for its own reasons, which this does not rely on.
  if (total <= 1) {
    return null;
  }
  const pct = Math.round((completed / total) * 100);
  return (
    <div className="procedure-progress-bar-wrap">
      <div className="procedure-progress-header">
        <span className="procedure-progress-label">Procedure Checklist</span>
        <span className="procedure-progress-count">{completed} of {total} completed ({pct}%)</span>
      </div>
      <div
        className="procedure-progress-track"
        role="progressbar"
        aria-valuenow={completed}
        aria-valuemin={0}
        aria-valuemax={total}
        aria-label="Procedure checklist progress"
      >
        {/* Drive the fill with transform: scaleX (GPU-composited, no layout thrash) rather than animating
            width; the track is role=progressbar so the fill is purely visual. */}
        <div className="procedure-progress-fill" style={{ transform: `scaleX(${completed / total})` }} />
      </div>
    </div>
  );
}

export interface StepCheckboxProps {
  stepIndex: number;
  isCompleted: boolean;
  onToggle: () => void;
  label?: string;
}

export function StepCheckbox({ stepIndex, isCompleted, onToggle, label }: StepCheckboxProps) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={isCompleted}
      aria-label={label ?? `Step ${stepIndex + 1} completed`}
      className={`step-check-btn ${isCompleted ? "checked" : ""}`}
      onClick={onToggle}
    >
      {/* The visible step number is the numbered-step badge (.answer-block.step::before) to the right of this
          ticker; the checkbox no longer renders its own number (that was the redundant second "1"). */}
      <span className="step-check-box">
        {isCompleted ? <Check size={14} className="step-check-icon" /> : null}
      </span>
    </button>
  );
}
