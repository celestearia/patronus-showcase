// Business Purpose: the right-panel Canvas — an auto-surfaced companion visual for an answer. It renders one of:
//   - a part SPOTLIGHT: the reticled part figure + grounded specs, so the FSE sees WHERE the part sits on the
//     board while reading the procedure. It is a located photograph, NOT a schematic — spike_33 measured that
//     a real vector schematic is not achievable from our source material; or
//   - a grounded TABLE: a reference table (reagents, settings, recipe) lifted verbatim from the answer's top
//     document, so the FSE can read the real values beside the prose.
//   Content is gateway-decided (the answer's canvas directive), grounded and cited to its source document.
// Criticality Level: [MED] — an aid beside a procedure; imagery is the REAL retrieved figure and table cells are
//   the REAL chunk text (never a synthetic diagram or a model-constructed table), so a value is what the manual says.
// Interconnections & Dependencies: CanvasDirective (types), FigureReticleViewer (panel mode). Rendered by the
//   right panel in App.tsx when its mode is "canvas".
import { FigureReticleViewer } from "./FigureReticleViewer";
import type { CanvasDirective, CanvasTable } from "./types";

export function Canvas({ canvas }: { canvas: CanvasDirective }) {
  if (canvas.kind === "table") {
    return <CanvasTableBody table={canvas.table} />;
  }
  return (
    <div className="canvas-body">
      <div className="canvas-head">
        <span className="canvas-kind">Spotlight</span>
        <h2 className="canvas-part" id="canvas-title" tabIndex={-1}>{canvas.part}</h2>
        {canvas.figure.title ? <span className="canvas-source">{canvas.figure.title}</span> : null}
      </div>
      <FigureReticleViewer figure={canvas.figure} containerMode="panel" />
      <p className="canvas-note" role="note">
        Where the part sits — highlighted on a figure from your manuals. Verify against the instrument in front of you.
      </p>
    </div>
  );
}

// CanvasTableBody renders the grounded table verbatim. The cells are the source chunk's text — we only lay them
// out; we never reformat, round, or infer a value. The table scrolls inside its own container so a wide table
// never forces the panel (or page) to scroll horizontally.
function CanvasTableBody({ table }: { table: CanvasTable }) {
  return (
    <div className="canvas-body">
      <div className="canvas-head">
        <span className="canvas-kind">Reference table</span>
        <h2 className="canvas-part" id="canvas-title" tabIndex={-1}>{table.title || "Table"}</h2>
        {table.source ? <span className="canvas-source">{table.source}</span> : null}
      </div>
      <div className="canvas-table-scroll" role="region" aria-label={table.title || "Reference table"} tabIndex={0}>
        <table className="canvas-table">
          <thead>
            <tr>
              {table.headers.map((h, i) => (
                <th key={i} scope="col">{h}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {table.rows.map((row, r) => (
              <tr key={r}>
                {row.map((cell, c) => (
                  <td key={c}>{cell}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="canvas-note" role="note">
        From your manuals, shown verbatim. Verify against the controlled document before you act on a value.
      </p>
    </div>
  );
}
