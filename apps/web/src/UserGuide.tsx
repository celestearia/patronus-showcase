// The in-app Field Service Engineer's guide: a modal dialog over the workspace.
//
// BUSINESS PURPOSE: an engineer needs the guide where the work is, not in a second browser window they
// have to find. It opens from the Patronus mark (top left) and from the command palette, renders in the
// reader's own theme, and closes back to exactly what they were doing.
//
// CRITICALITY: LOW for the app's function, HIGH for its accessibility story — this is the longest-form
// reading surface in Patronus, so it is the one that has to get focus, landmarks and headings right.
//
// DEPENDENCIES: userGuideContent.ts for every word (the SAME module that generates the standalone page —
// never duplicate prose here), icons.tsx, styles.css (.ug-*). Escape is handled here rather than in App's
// global chain because this dialog is modal and must always win Escape while it is up.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { guideSections, guideStandfirst, guideTitle, type GuideBlock, type GuideSection } from "./userGuideContent";
import { PatronusMark, X } from "./icons";

/** Where the app serves the guide screenshots from. The content module stores paths relative to the
 *  STANDALONE page (UserGuide/index.html), which is the one that must keep working from a file:// URL;
 *  the app rewrites them onto its own static route. */
const SCREENSHOT_BASE = "/userguide/";

function screenshotUrl(src: string): string {
  return SCREENSHOT_BASE + src.replace(/^(\.\/)?screenshots\//, "");
}

/** Selector for the things Tab can reach inside the dialog. */
const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])';

export function UserGuide(props: {
  open: boolean;
  onClose: () => void;
  /** The control that opened the guide; focus returns here on close so the keyboard does not lose its place. */
  invokerRef?: React.RefObject<HTMLElement | null>;
}) {
  const { open, onClose, invokerRef } = props;
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  // The section the reader is in, so the contents rail can mark it current. Driven by scroll position
  // rather than by clicks, so it stays honest when they scroll past a section instead of jumping to it.
  const [current, setCurrent] = useState(guideSections[0]?.id ?? "");

  // Focus the heading on open (it is tabIndex=-1), and hand focus back to the invoker on close. Reading
  // the invoker in the cleanup rather than capturing it keeps this correct if the ref is reassigned.
  useEffect(() => {
    if (!open) {
      return;
    }
    const previouslyFocused = document.activeElement as HTMLElement | null;
    headingRef.current?.focus();
    return () => {
      const back = invokerRef?.current ?? previouslyFocused;
      back?.focus?.();
    };
  }, [open, invokerRef]);

  // Escape closes, and Tab is trapped inside the dialog. A modal that leaks Tab into the page behind it
  // strands a keyboard reader in content they cannot see.
  useEffect(() => {
    if (!open) {
      return;
    }
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.stopPropagation();
        onClose();
        return;
      }
      if (event.key !== "Tab" || !dialogRef.current) {
        return;
      }
      // Every focusable in this dialog is always visible — there are no hidden panes to skip — so DOM
      // order is the tab order, with no visibility filtering to get wrong.
      const focusable = Array.from(dialogRef.current.querySelectorAll<HTMLElement>(FOCUSABLE));
      if (focusable.length === 0) {
        return;
      }
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active = document.activeElement as HTMLElement | null;
      // Wrap at both ends, and pull focus in if it somehow sits outside the dialog already.
      if (event.shiftKey && (active === first || !dialogRef.current.contains(active))) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (active === last || !dialogRef.current.contains(active))) {
        event.preventDefault();
        first.focus();
      }
    }
    // Capture phase so Escape reaches this before App's global Escape chain closes a panel behind us.
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [open, onClose]);

  // Mark the section the reader has scrolled to. IntersectionObserver is absent in some test environments,
  // so this degrades to "the first section stays current" rather than throwing.
  useEffect(() => {
    if (!open || typeof IntersectionObserver === "undefined" || !bodyRef.current) {
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        const visible = entries
          .filter((entry) => entry.isIntersecting)
          .sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top)[0];
        if (visible?.target.id) {
          setCurrent(visible.target.id);
        }
      },
      { root: bodyRef.current, rootMargin: "0px 0px -70% 0px" }
    );
    bodyRef.current.querySelectorAll("section[id]").forEach((section) => observer.observe(section));
    return () => observer.disconnect();
  }, [open]);

  const jumpTo = useCallback((id: string) => {
    const target = bodyRef.current?.querySelector<HTMLElement>(`#${id}`);
    if (!target) {
      return;
    }
    target.scrollIntoView({ behavior: "smooth", block: "start" });
    // Move focus to the section heading too, so a keyboard reader lands where the eye lands.
    target.querySelector<HTMLElement>("h3")?.focus();
    setCurrent(id);
  }, []);

  const sections = useMemo(() => guideSections, []);

  if (!open) {
    return null;
  }

  return (
    <div className="ug-scrim" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div
        className="ug-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="ug-heading"
        ref={dialogRef}
      >
        <header className="ug-head">
          <span className="ug-head-mark" aria-hidden="true">
            <PatronusMark size={20} />
          </span>
          <div className="ug-head-text">
            <h2 className="ug-heading" id="ug-heading" tabIndex={-1} ref={headingRef}>
              User guide
            </h2>
            <p className="ug-head-sub">{guideTitle}</p>
          </div>
          <button type="button" className="ug-x" onClick={onClose} aria-label="Close the user guide">
            <X size={18} />
          </button>
        </header>

        <div className="ug-split">
          <nav className="ug-nav" aria-label="Guide contents">
            <ol className="ug-nav-list">
              {sections.map((section, index) => (
                <li key={section.id}>
                  <button
                    type="button"
                    className={`ug-nav-link ${current === section.id ? "is-current" : ""}`}
                    aria-current={current === section.id ? "true" : undefined}
                    onClick={() => jumpTo(section.id)}
                  >
                    <span className="ug-nav-num" aria-hidden="true">
                      {String(index + 1).padStart(2, "0")}
                    </span>
                    {section.nav}
                  </button>
                </li>
              ))}
            </ol>
          </nav>

          <div className="ug-body" ref={bodyRef} tabIndex={-1}>
            <p className="ug-standfirst">{guideStandfirst}</p>
            {sections.map((section, index) => (
              <GuideSectionView key={section.id} section={section} number={index + 1} />
            ))}
            <p className="ug-colophon">
              Patronus: local, private, grounded. The same guide ships as a page you can open without the
              app, at <code>UserGuide/index.html</code>.
            </p>
          </div>
        </div>
      </div>
    </div>
  );
}

function GuideSectionView({ section, number }: { section: GuideSection; number: number }) {
  return (
    <section className="ug-section" id={section.id} aria-labelledby={`${section.id}-h`}>
      <h3 className="ug-section-title" id={`${section.id}-h`} tabIndex={-1}>
        <span className="ug-section-num" aria-hidden="true">{String(number).padStart(2, "0")}</span>
        {section.title}
      </h3>
      {section.blocks.map((block, index) => (
        <GuideBlockView key={index} block={block} />
      ))}
    </section>
  );
}

function GuideBlockView({ block }: { block: GuideBlock }) {
  switch (block.kind) {
    case "prose":
      return <p className="ug-p">{block.text}</p>;
    case "subheading":
      return <h4 className="ug-h4">{block.text}</h4>;
    case "list":
      return (
        <ul className="ug-list">
          {block.items.map((item, index) => (
            <li key={index}>{item}</li>
          ))}
        </ul>
      );
    case "examples":
      return (
        <ul className="ug-examples">
          {block.items.map((item, index) => (
            <li key={index}>
              <q>{item}</q>
            </li>
          ))}
        </ul>
      );
    case "figure":
      return (
        <figure className="ug-figure">
          <img src={screenshotUrl(block.src)} alt={block.alt} loading="lazy" decoding="async" />
          {block.caption ? <figcaption>{block.caption}</figcaption> : null}
        </figure>
      );
    case "table":
      return (
        <div className="ug-table-wrap">
          <table className="ug-table">
            <thead>
              <tr>
                {block.columns.map((column) => (
                  <th key={column} scope="col">
                    {column}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((row, rowIndex) => (
                <tr key={rowIndex}>
                  {row.map((cell, cellIndex) =>
                    cellIndex === 0 ? (
                      <th key={cellIndex} scope="row">
                        {cell}
                      </th>
                    ) : (
                      <td key={cellIndex}>{cell}</td>
                    )
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    case "aside":
      return (
        <aside className={`ug-aside ug-aside-${block.tone}`}>
          <p className="ug-aside-title">{block.title}</p>
          <p className="ug-aside-text">{block.text}</p>
        </aside>
      );
    case "keys":
      return (
        <div className="ug-table-wrap">
          <table className="ug-table ug-keys">
            <thead>
              <tr>
                <th scope="col">Key</th>
                <th scope="col">Does</th>
              </tr>
            </thead>
            <tbody>
              {block.rows.map((row) => (
                <tr key={row.keys}>
                  <th scope="row">
                    <kbd>{row.keys}</kbd>
                  </th>
                  <td>{row.does}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
  }
}
