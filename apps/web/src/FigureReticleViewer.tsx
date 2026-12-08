// Business Purpose: the shared interactive figure viewer — a pan/zoomable figure with human-authored component
//   reticles + grounded specs. Used in two container modes: "modal" (the click-to-enlarge lightbox, portaled
//   over a dimmed backdrop) and "panel" (embedded in the right-hand Canvas). One implementation so the two never
//   drift.
// Criticality Level: [MED] — the FSE inspects hardware here (where a part sits on the board). Imagery is the REAL
//   retrieved figure via the gateway asset proxy — grounded, cited, never a synthetic diagram.
// Interconnections & Dependencies: reticle geometry from figureRegions.ts, grounded specs from figureSpecs.ts.
//   Rendered by FigureView (modal) and Canvas (panel) in App.tsx.
import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { Figure } from "./types";
import { regionsForFigure } from "./figureRegions";
import { specForAlias, type FigureSpec } from "./figureSpecs";
import { RotateCcw, X, ZoomIn, ZoomOut } from "./icons";

const ZOOM_MIN = 1;
const ZOOM_MAX = 5;
const clampZoom = (z: number) => Math.min(Math.max(z, ZOOM_MIN), ZOOM_MAX);

// figureAssetUrl builds the gateway asset-proxy URL for a figure. The browser fetches images by filename through
// the gateway (which validates + proxies), NEVER a model-supplied URL.
export function figureAssetUrl(image: string): string {
  return `/api/asset?name=${encodeURIComponent(image)}`;
}

export type FigureViewerMode = "modal" | "panel";

export function FigureReticleViewer({
  figure,
  containerMode,
  onClose
}: {
  figure: Figure;
  containerMode: FigureViewerMode;
  onClose?: () => void;
}) {
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const draggingRef = useRef(false);
  const movedRef = useRef(false); // suppress a backdrop close when a pan drag ends outside the image (modal only)
  const startRef = useRef({ x: 0, y: 0 });
  const pinchRef = useRef<number | null>(null);
  const pinchZoomRef = useRef(1);

  const reset = useCallback(() => {
    setZoom(1);
    setPan({ x: 0, y: 0 });
  }, []);
  const zoomBy = useCallback((delta: number) => {
    setZoom((z) => {
      const next = clampZoom(Number((z + delta).toFixed(2)));
      if (next <= 1) {
        setPan({ x: 0, y: 0 }); // fully zoomed out -> recentre so the image can't be stranded off-screen
      }
      return next;
    });
  }, []);

  // Global keyboard shortcuts are MODAL-only: in the panel they'd hijack Escape / +/-/arrows while the FSE types
  // in the composer. The panel zooms via the wheel and the control buttons instead.
  useEffect(() => {
    if (containerMode !== "modal") {
      return;
    }
    const onKey = (event: KeyboardEvent) => {
      switch (event.key) {
        case "Escape":
          return onClose?.();
        case "+":
        case "=":
          event.preventDefault();
          return zoomBy(0.4);
        case "-":
        case "_":
          event.preventDefault();
          return zoomBy(-0.4);
        case "0":
          event.preventDefault();
          return reset();
        case "ArrowLeft":
          event.preventDefault();
          return setPan((p) => ({ ...p, x: p.x + 48 }));
        case "ArrowRight":
          event.preventDefault();
          return setPan((p) => ({ ...p, x: p.x - 48 }));
        case "ArrowUp":
          event.preventDefault();
          return setPan((p) => ({ ...p, y: p.y + 48 }));
        case "ArrowDown":
          event.preventDefault();
          return setPan((p) => ({ ...p, y: p.y - 48 }));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [containerMode, onClose, zoomBy, reset]);

  const onWheel = (e: React.WheelEvent) => {
    e.preventDefault();
    zoomBy(e.deltaY < 0 ? 0.3 : -0.3);
  };
  const onPointerDown = (e: React.PointerEvent) => {
    if (zoom <= 1) return;
    draggingRef.current = true;
    movedRef.current = false;
    startRef.current = { x: e.clientX - pan.x, y: e.clientY - pan.y };
  };
  const onPointerMove = (e: React.PointerEvent) => {
    if (!draggingRef.current) return;
    movedRef.current = true;
    setPan({ x: e.clientX - startRef.current.x, y: e.clientY - startRef.current.y });
  };
  const endDrag = () => {
    draggingRef.current = false;
  };
  const touchGap = (t: React.TouchList) => Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY);
  const onTouchStart = (e: React.TouchEvent) => {
    if (e.touches.length === 2) {
      pinchRef.current = touchGap(e.touches);
      pinchZoomRef.current = zoom;
    }
  };
  const onTouchMove = (e: React.TouchEvent) => {
    if (e.touches.length === 2 && pinchRef.current) {
      setZoom(clampZoom(Number((pinchZoomRef.current * (touchGap(e.touches) / pinchRef.current)).toFixed(2))));
    }
  };
  const onTouchEnd = () => {
    pinchRef.current = null;
  };

  // Curated component reticles for this figure (spike 18 Stage 1) — human-authored, grounded regions, never
  // VLM-predicted; empty for figures not yet curated (then it's a plain zoomable figure).
  const regions = regionsForFigure(figure.image);
  // Grounded, cited specs for any reticled component whose alias resolves in the local map (figureSpecs). The
  // value never lives in committed code — absent locally, only the label shows.
  const regionSpecs = regions
    .map((region) => ({ label: region.label, spec: specForAlias(region.spec) }))
    .filter((entry): entry is { label: string; spec: FigureSpec } => entry.spec !== undefined);

  // Reset restores BOTH zoom and pan, so it is live whenever either has moved — a figure dragged at 100%
  // still needs recentring.
  const isTransformed = zoom > ZOOM_MIN || pan.x !== 0 || pan.y !== 0;

  const stop = (event: React.MouseEvent) => event.stopPropagation();

  const body = (
    <>
      {/* One control, three segments — not four chips. The group owns the border; the segments inside it are
          borderless and earn their shape from the hover fill, and a hairline separates ADJUSTING the zoom
          from RESTORING it. Each segment also disables at its own limit: a zoom-out that does nothing at
          100% is misleading state, not a harmless no-op. */}
      <div className="figure-lightbox-controls" role="group" aria-label="Figure zoom" onClick={stop}>
        <button
          type="button"
          className="icon-btn"
          aria-label="Zoom out"
          disabled={zoom <= ZOOM_MIN}
          onClick={() => zoomBy(-0.4)}
        >
          <ZoomOut size={16} />
        </button>
        <span className="figure-lightbox-zoom" aria-live="off">{Math.round(zoom * 100)}%</span>
        <button
          type="button"
          className="icon-btn"
          aria-label="Zoom in"
          disabled={zoom >= ZOOM_MAX}
          onClick={() => zoomBy(0.4)}
        >
          <ZoomIn size={16} />
        </button>
        <span className="figure-lightbox-divider" aria-hidden="true" />
        <button
          type="button"
          className="icon-btn"
          aria-label="Reset zoom"
          disabled={!isTransformed}
          onClick={reset}
        >
          <RotateCcw size={16} />
        </button>
        {onClose ? (
          <button type="button" className="icon-btn figure-lightbox-close" aria-label="Close figure" onClick={onClose}>
            <X size={18} />
          </button>
        ) : null}
      </div>
      <div
        className="figure-lightbox-stage"
        onWheel={onWheel}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endDrag}
        onPointerLeave={endDrag}
        onTouchStart={onTouchStart}
        onTouchMove={onTouchMove}
        onTouchEnd={onTouchEnd}
        onTouchCancel={onTouchEnd}
        onDoubleClick={() => (zoom > 1 ? reset() : zoomBy(1.5))}
        style={{ cursor: zoom > 1 ? (draggingRef.current ? "grabbing" : "grab") : "zoom-in", touchAction: "none" }}
      >
        <div
          className="figure-lightbox-frame"
          style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})` }}
          onClick={stop}
        >
          <img className="figure-lightbox-img" src={figureAssetUrl(figure.image)} alt={figure.caption || figure.label} draggable={false} />
          {regions.map((region, index) => (
            <div
              key={index}
              className="figure-region"
              style={{ left: `${region.x * 100}%`, top: `${region.y * 100}%`, width: `${region.w * 100}%`, height: `${region.h * 100}%` }}
            >
              <span className="figure-region-label">{region.label}</span>
            </div>
          ))}
        </div>
      </div>
      <div className="figure-lightbox-caption" onClick={stop}>
        <span className="figure-lightbox-source">{figure.title || figure.label}</span>
        {figure.caption ? <p>{figure.caption}</p> : null}
        {regionSpecs.length > 0 ? (
          <dl className="figure-spec-list">
            {regionSpecs.map((entry) => (
              <div className="figure-spec" key={entry.label}>
                <dt>{entry.label}</dt>
                <dd>
                  {entry.spec.value}
                  <span className="figure-spec-cite"> — {entry.spec.source}</span>
                </dd>
              </div>
            ))}
          </dl>
        ) : null}
      </div>
    </>
  );

  if (containerMode === "panel") {
    // Embedded in the Canvas: no portal, no backdrop, no dialog role — the panel owns the surface.
    return <div className="figure-viewer figure-viewer-panel">{body}</div>;
  }
  // Modal: portal over a dimmed backdrop; a backdrop click closes (unless a pan drag just ended there).
  return createPortal(
    <div
      className="figure-lightbox figure-viewer"
      role="dialog"
      aria-modal="true"
      aria-label={figure.label}
      onClick={() => {
        if (!movedRef.current) {
          onClose?.();
        }
      }}
    >
      {body}
    </div>,
    document.body
  );
}
