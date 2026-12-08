// Business Purpose: Quick contextual popover preview for citation chips on hover and focus,
//   giving field technicians immediate provenance metadata without breaking context.
// Criticality Level: [MEDIUM] — ergonomics enhancer; fails safely by simply not showing preview.
// Interconnections & Dependencies: Sits in answer card footer citations; triggers on citation chip
//   mouse/focus events; respects prefers-reduced-motion.

import React, { useState, useRef, useEffect } from "react";
import type { Citation } from "./types";
import { BookOpen, FileText } from "./icons";

export interface CitationPopoverProps {
  citation: Citation;
  children: React.ReactNode;
}

export function CitationPopover({ citation, children }: CitationPopoverProps) {
  const [isVisible, setIsVisible] = useState(false);
  const timeoutRef = useRef<number | null>(null);

  function handleMouseEnter() {
    if (timeoutRef.current !== null) {
      window.clearTimeout(timeoutRef.current);
    }
    timeoutRef.current = window.setTimeout(() => {
      setIsVisible(true);
    }, 180);
  }

  function handleMouseLeave() {
    if (timeoutRef.current !== null) {
      window.clearTimeout(timeoutRef.current);
    }
    timeoutRef.current = window.setTimeout(() => {
      setIsVisible(false);
    }, 120);
  }

  // Clear the pending hover timer on unmount, so a queued show/hide can't setState on a torn-down
  // component. A single ref is enough: each handler clears it before arming, so only one is ever live.
  useEffect(() => {
    return () => {
      if (timeoutRef.current !== null) {
        window.clearTimeout(timeoutRef.current);
      }
    };
  }, []);

  const tooltipId = `citation-popover-${citation.id.replace(/[^a-zA-Z0-9_-]/g, "_")}`;
  const isDoc = citation.sourceType === "manual";
  const isCase = citation.sourceType === "salesforce";

  return (
    <div
      className="citation-popover-anchor"
      onMouseEnter={handleMouseEnter}
      onMouseLeave={handleMouseLeave}
      onFocus={handleMouseEnter}
      onBlur={handleMouseLeave}
    >
      <div aria-describedby={isVisible ? tooltipId : undefined}>
        {children}
      </div>
      {isVisible ? (
        <div
          id={tooltipId}
          role="tooltip"
          className="citation-popover-bubble"
          aria-live="polite"
        >
          <div className="citation-popover-header">
            {isDoc ? <FileText size={14} /> : <BookOpen size={14} />}
            <span className="citation-popover-type">
              {isDoc ? "Technical Document" : isCase ? "Salesforce Case" : "Corpus Reference"}
            </span>
          </div>
          <div className="citation-popover-title">{citation.label}</div>
          <div className="citation-popover-hint">
            Click to view full sections and details in side panel
          </div>
        </div>
      ) : null}
    </div>
  );
}
