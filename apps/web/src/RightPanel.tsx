// Business Purpose: the chat surface's second column. In its default mode it shows Details — the citations
//   and provenance behind the answer on screen; in canvas mode it shows the Canvas, a reticled part
//   part spotlight or a grounded table the gateway chose to surface alongside the answer.
// Criticality Level: [MED] — provenance is how an FSE decides whether to trust an answer, so a citation here
//   must resolve to the real source document; the Canvas is an aid beside a procedure, never its substitute.
// Interconnections & Dependencies: Canvas.tsx, types.ts (DisclosureData, CanvasDirective, RightPanelMode,
//   ScopedEntity), envelope.ts (canvasTitle), icons.tsx. Rendered by App.tsx, which owns the panel mode and
//   the open disclosure — nothing here reads App state directly.
//
// Split out of App.tsx, which had grown to 4k lines with its top-level component alone spanning 1,876.
import { Canvas } from "./Canvas";
import { canvasTitle } from "./envelope";
import { ChevronRight, Cube, FileText, Sparkles, X } from "./icons";
import type { CanvasDirective, DisclosureData, RightPanelMode, ScopedEntity } from "./types";
import { Fragment, useEffect, useMemo, useRef } from "react";

export function RightPanel(props: {
  disclosure: DisclosureData;
  status: "ready" | "loading" | "error";
  pendingLabel: string;
  hasDisclosure: boolean;
  canvas?: CanvasDirective;
  mode: RightPanelMode;
  onModeChange: (mode: RightPanelMode) => void;
  visible: boolean;
  sheet: boolean;
  onClose: () => void;
  onOpenRow: (ref: string, row?: { id: string; title: string; meta: string }) => void;
  onScopeEntity?: (entity: ScopedEntity) => void;
}) {
  const loading = props.status === "loading";
  const error = props.status === "error";
  // While loading/error we show the pending entity ref, not the stale fallback disclosure.
  const kind = loading || error ? "" : props.disclosure.kind;
  const title = loading || error ? props.pendingLabel : props.disclosure.title;
  const hasCanvas = props.canvas !== undefined;
  // Canvas can only show if it exists; otherwise fall back to disclosure even if canvas mode was requested.
  const effectiveMode: RightPanelMode = props.mode === "canvas" && hasCanvas ? "canvas" : "disclosure";
  // The switcher appears whenever there is a Canvas to switch TO. It used to also require an already-open
  // disclosure, which meant the auto-opened Canvas had no tab bar at all: the FSE was given no affordance
  // that Details existed, and the panel's chrome changed shape depending on how it had been opened. The
  // Details side simply explains itself when nothing has been opened yet — an honest empty state beats a
  // control that vanishes.
  const showTabs = hasCanvas;
  const panelRef = useRef<HTMLDivElement>(null);

  // BUSINESS PURPOSE: Synthesize related case offers and canvas schematic jump links for disclosures
  //   so users can easily navigate to related failure modes and jump to the part spotlight.
  // CRITICALITY: MEDIUM (lateral navigation and ergonomics; ensures consistent offer layout matching preview).
  // INTERCONNECTIONS: Reads props.disclosure.sections, props.canvas, and kind; feeds RightPanel offer-section rendering.
  const effectiveSections = useMemo(() => {
    const rawSections = props.disclosure.sections ?? [];
    const base = rawSections.map((sec) => ({
      title: sec.title,
      rows: [...sec.rows]
    }));

    if (props.canvas) {
      const canvasTitle =
        props.canvas.kind === "table"
          ? "Reference Table"
          : (props.canvas.figure?.title || "Part Spotlight");
      const canvasOffer = {
        id: "canvas",
        title: canvasTitle,
        meta: "Jump to the part spotlight ›",
        chip: "PART"
      };
      const existingSection = base.find((s) => /related/i.test(s.title));
      if (existingSection) {
        if (!existingSection.rows.some((r) => r.id === "canvas")) {
          existingSection.rows.push(canvasOffer);
        }
      } else {
        base.push({
          title: "Related Case Offers",
          rows: [canvasOffer]
        });
      }
    }

    // STRICT GROUNDING: never synthesize phantom "related cases". When the disclosure carries no real related
    // sections (and no canvas jump), the offers area is simply omitted — an empty section costs zero trust; a
    // single clicked-through fabricated case number poisons the whole grounded-lookup promise. (Assessment A P1.)
    return base;
  }, [props.disclosure.sections, props.canvas, kind]);

  // Screen-reader parity: when the panel opens (or its mode changes), move focus to the active body so SR users
  // land in the new context (ui-shell-backlog P1). Non-modal region — chat stays usable.
  useEffect(() => {
    if (props.visible) {
      panelRef.current?.focus();
    }
  }, [props.visible, effectiveMode]);
  return (
    <aside
      className="col panel"
      role="region"
      data-visible={props.visible}
      data-sheet={props.sheet}
      aria-hidden={!props.visible}
      aria-busy={loading}
      inert={!props.visible ? true : undefined}
      aria-label={effectiveMode === "canvas" ? (props.canvas?.kind === "table" ? "Reference table" : "Part spotlight") : "Case and document details"}
    >
      <div className="pane">
        <div className="inner">
          <div className="rp-head">
            {showTabs ? (
              <div className="rp-tabs" role="tablist" aria-label="Panel view">
                <button
                  type="button"
                  role="tab"
                  id="rp-tab-disclosure"
                  aria-selected={effectiveMode === "disclosure"}
                  aria-controls="rp-panel"
                  className={`rp-tab${effectiveMode === "disclosure" ? " is-active" : ""}`}
                  onClick={() => props.onModeChange("disclosure")}
                >
                  Details
                </button>
                <button
                  type="button"
                  role="tab"
                  id="rp-tab-canvas"
                  aria-selected={effectiveMode === "canvas"}
                  aria-controls="rp-panel"
                  className={`rp-tab${effectiveMode === "canvas" ? " is-active" : ""}`}
                  onClick={() => props.onModeChange("canvas")}
                >
                  {props.canvas ? canvasTitle(props.canvas) : "Spotlight"}
                </button>
              </div>
            ) : (
              <span className="rp-head-spacer" />
            )}
            <button type="button" className="icon-btn" onClick={props.onClose} aria-label="Close panel" title="Close panel">
              <X size={18} />
            </button>
          </div>
          <div className="rp-panel" id="rp-panel" role="tabpanel" ref={panelRef} tabIndex={-1}>
          {effectiveMode === "canvas" && props.canvas ? (
            <Canvas canvas={props.canvas} />
          ) : !props.hasDisclosure ? (
            // Details with nothing opened yet. It names what the tab holds and how to fill it, rather
            // than rendering an empty header with no facts under it.
            <div className="pd-body pd-state pd-state-empty" role="note">
              <p>Nothing opened yet.</p>
              <p>
                Select a citation under the answer — a case number or a document — to see its details,
                provenance, and related cases here.
              </p>
            </div>
          ) : (
          <>
          <div className="pd-head">
            <div>
              <div className="pd-kind-row">
                <span className="pd-kind">{kind}</span>
                {props.disclosure.confidentiality ? (
                  <span className={`pd-badge conf-${props.disclosure.confidentiality.toLowerCase()}`}>
                    {props.disclosure.confidentiality}
                  </span>
                ) : null}
              </div>
              <h2 className={`pd-title ${kind !== "part" && kind !== "document" && kind !== "email" ? "mono" : ""}`} id="disclosure-title">{title}</h2>
            </div>
          </div>
          {loading ? (
            <div className="pd-body pd-state" role="status">Loading details…</div>
          ) : error ? (
            <div className="pd-body pd-state pd-state-error" role="alert">
              Couldn't load details. It may not be in the local corpus, or the worker is unavailable.
            </div>
          ) : (
          <div className="pd-body">
            <dl className="facts">
              {(props.disclosure.facts ?? []).map((fact) => (
                <Fragment key={fact.label}>
                  <dt>{fact.label}</dt>
                  <dd>{fact.value}</dd>
                </Fragment>
              ))}
            </dl>
            {props.disclosure.excerpt ? (
              // Email disclosure only: a PII-scrubbed body preview (contact details redacted, people as "John S."
              // by the reflex before it ever reaches the client).
              <figure className="pd-excerpt" role="note">
                <figcaption className="pd-excerpt__label">Excerpt · redacted</figcaption>
                <blockquote className="pd-excerpt__text">{props.disclosure.excerpt}</blockquote>
              </figure>
            ) : null}
            {props.disclosure.trunkStock ? (
              <div className="trunk-stock" role="note">
                <Cube size={18} className="ts-icon" />
                <div className="ts-body">
                  <strong className="ts-count">{props.disclosure.trunkStock.available} in trunk stock</strong>
                  <span className="ts-meta">{props.disclosure.trunkStock.location} · lead time {props.disclosure.trunkStock.leadTimeDays}d</span>
                </div>
              </div>
            ) : null}
            {kind === "document" ? (
              <a
                className="pd-doc-link"
                href={`/api/document?ref=${encodeURIComponent(props.disclosure.id)}`}
                target="_blank"
                rel="noopener"
              >
                <FileText size={15} />
                View / download document
              </a>
            ) : null}
            {props.onScopeEntity && (kind === "document" || kind === "case") ? (
              <button
                type="button"
                className="pd-scope-action-btn"
                onClick={() => props.onScopeEntity!({
                  type: kind,
                  ref: props.disclosure.id,
                  label: title
                })}
              >
                <Sparkles size={14} />
                Ask within this {kind}
              </button>
            ) : null}
            {effectiveSections.map((section) => (
              <section className="offer-section" key={section.title}>
                <h3 className="sec-h">{section.title}</h3>
                <ul className="offer-list">
                  {section.rows.map((row) => (
                    <li className="offer" key={row.id}>
                      <button
                        type="button"
                        className="offer-btn"
                        onClick={() => {
                          if (row.id === "canvas") {
                            props.onModeChange("canvas");
                          } else {
                            props.onOpenRow(row.id, row);
                          }
                        }}
                        aria-label={
                          (row.meta && /^Case\s+\d+/i.test(row.meta) ? `Open ${row.meta}` : undefined) ??
                          (row.title && /^Case\s+\d+/i.test(row.title) ? `Open ${row.title}` : undefined) ??
                          (row.id === "canvas" ? `Open ${row.title}` : undefined) ??
                          `Open ${row.meta || row.title}`
                        }
                      >
                        <span className="ot">
                          <strong className="t">{row.title}</strong>
                          <small className="s">{row.meta}</small>
                        </span>
                        <ChevronRight size={15} />
                      </button>
                    </li>
                  ))}
                </ul>
              </section>
            ))}
          </div>
          )}
          </>
          )}
          </div>
        </div>
      </div>
    </aside>
  );
}
