// Business Purpose: turn UNTRUSTED gateway payloads into the typed shapes the UI renders — structured
//   answers, canvas directives, figures, entities, citations — and parse an answer's markdown into designed
//   blocks. Every normaliser validates structurally and DROPS what it cannot vouch for rather than coercing a
//   half-valid payload into something that renders as fact.
// Criticality Level: [HIGH] — this is the trust boundary between the gateway and the screen. A normaliser
//   that is too permissive puts unverified content in front of an engineer as though it were grounded.
// Interconnections & Dependencies: types.ts only — no React, no component state, which is why it lives apart
//   from App.tsx. Consumed by App.tsx (streaming envelopes), ThreadView.tsx (block rendering) and
//   RightPanel.tsx (canvas titles).
import type { CanvasDirective, EntityRef, Figure, StructuredAnswer, StructuredAnswerBlock } from "./types";

// Envelope normalisation + answer-markdown parsing.
//
// Everything here turns UNTRUSTED gateway payloads into the typed shapes the UI renders: each
// normaliser validates structurally and DROPS what it cannot vouch for, rather than coercing a
// half-valid payload into something that renders as fact. Pure data in, pure data out — no React,
// no component state — which is why it lives apart from App.tsx rather than inside its 4k lines.

export function normalizeStructuredAnswer(payload: unknown): StructuredAnswer | null {
  if (!isRecord(payload) || payload.type !== "patronus_answer") {
    return null;
  }
  const confidence = typeof payload.confidence === "string" ? payload.confidence : "";
  if (!["model_only", "low", "medium", "high", "refusal"].includes(confidence)) {
    return null;
  }
  if (!Array.isArray(payload.blocks) || payload.blocks.length === 0) {
    return null;
  }
  const raw: { type: StructuredAnswerBlock["type"]; text: string; title?: string }[] = [];
  for (const rawBlock of payload.blocks) {
    if (!isRecord(rawBlock)) {
      return null;
    }
    const blockType = typeof rawBlock.type === "string" ? rawBlock.type : "";
    const text = typeof rawBlock.text === "string" ? rawBlock.text : "";
    const title = typeof rawBlock.title === "string" ? rawBlock.title.trim() : undefined;
    if (!["summary", "step", "note", "escalation"].includes(blockType) || text.trim() === "") {
      return null;
    }
    raw.push({ type: blockType as StructuredAnswerBlock["type"], text, title });
  }

  // The grounded worker path wraps its whole reply in ONE summary block. Expand that markdown into
  // the designed card's typed blocks (summary + steps + notes). A path that already emitted multiple
  // typed blocks is kept as-is (markup stripped per block). Either way, text lands in escaped nodes.
  let blocks: StructuredAnswerBlock[];
  if (raw.length === 1 && raw[0].type === "summary") {
    const expanded = parseAnswerBlocks(raw[0].text);
    blocks = expanded.length > 0 ? expanded : [{ type: "summary", text: cleanInline(raw[0].text) }];
  } else {
    blocks = raw.map((b) => ({
      type: b.type,
      title: b.title ? stripMarkdownMarkup(b.title).trim() || undefined : undefined,
      text: cleanInline(b.text)
    }));
  }
  if (blocks.some((b) => b.text === "")) {
    return null;
  }
  return {
    type: "patronus_answer",
    confidence: confidence as StructuredAnswer["confidence"],
    blocks,
    citations: normalizeCitations(payload.citations),
    figures: normalizeFigures(payload.figures),
    figuresAnchored: payload.figures_anchored === true,
    clarify: payload.clarify === true,
    clarifyInstruments: Array.isArray(payload.clarify_instruments)
      ? payload.clarify_instruments.filter((v): v is string => typeof v === "string")
      : undefined,
    thought: typeof payload.thought === "string" && payload.thought.trim() !== "" ? payload.thought.trim() : undefined,
    canvas: normalizeCanvas(payload.canvas)
  };
}

// normalizeCanvas maps the envelope's canvas directive to a CanvasDirective, fail-closed: anything malformed is
// dropped so the Canvas never auto-opens on a broken or spoofed payload. Two kinds:
//   - "schematic": the figure must carry an image and part must be non-empty. (Unlike normalizeFigures it does
//     NOT require a [Figure N] label — the canvas figure is the panel's single figure, not an inline marker.)
//   - "table": headers must be a non-empty list and rows a list of lists; cells are coerced to strings so a
//     single odd value can't break the render, but a table with no headers or no rows is dropped.
export function normalizeCanvas(payload: unknown): CanvasDirective | undefined {
  if (!isRecord(payload)) {
    return undefined;
  }
  if (payload.kind === "table") {
    return normalizeCanvasTable(payload.table);
  }
  if (payload.kind !== "schematic" || !isRecord(payload.figure)) {
    return undefined;
  }
  const fig = payload.figure;
  const image = typeof fig.image === "string" ? fig.image.trim() : "";
  const part = typeof payload.part === "string" ? payload.part.trim() : "";
  if (!image || !part) {
    return undefined;
  }
  const label = typeof fig.label === "string" ? fig.label.trim() : "";
  const caption = typeof fig.caption === "string" ? fig.caption.trim() : "";
  const title = typeof fig.title === "string" ? fig.title.trim() : "";
  return { kind: "schematic", part, figure: { label, image, caption, ...(title ? { title } : {}) } };
}

function normalizeCanvasTable(payload: unknown): CanvasDirective | undefined {
  if (!isRecord(payload) || !Array.isArray(payload.headers) || !Array.isArray(payload.rows)) {
    return undefined;
  }
  const headers = payload.headers.map((h) => (typeof h === "string" ? h : String(h ?? "")));
  const rows = payload.rows
    .filter((r): r is unknown[] => Array.isArray(r))
    .map((r) => r.map((cell) => (typeof cell === "string" ? cell : String(cell ?? ""))));
  if (headers.length < 2 || rows.length === 0) {
    return undefined; // no real header row or no data -> not a table worth surfacing
  }
  const title = typeof payload.title === "string" ? payload.title.trim() : "";
  const source = typeof payload.source === "string" ? payload.source.trim() : "";
  return { kind: "table", table: { headers, rows, ...(title ? { title } : {}), ...(source ? { source } : {}) } };
}

// canvasTitle is the human label for a canvas kind — the right-panel tab label and its region aria-label.
//
// NOTE the asymmetry: the WIRE kind stays "schematic" while the LABEL is "Spotlight". Renaming the wire
// value would couple a UI deploy to a gateway deploy — an older gateway still sending "schematic" would
// silently drop the Canvas — and it buys nothing a user can see. The label is the thing that was wrong:
// the figure is a photograph showing WHERE a part sits, not a schematic of it (spike_33 closed the
// vectorisation work that would have made it one).
export function canvasTitle(canvas: CanvasDirective): string {
  return canvas.kind === "table" ? "Table" : "Spotlight";
}

// canvasIdentity is a STABLE key for "auto-open this canvas once". It must change only when the canvas content
// changes, so a streaming re-render of the same answer does not re-open the panel and fight a manual switch.
export function canvasIdentity(canvas: CanvasDirective): string {
  if (canvas.kind === "table") {
    return `table|${canvas.table.source ?? ""}|${canvas.table.title ?? ""}|${canvas.table.headers.join(",")}`;
  }
  return `schematic|${canvas.figure.image}|${canvas.part}`;
}

// normalizeFigures maps the gateway envelope's figures[] to the Figure[] the renderer places inline. Only
// well-formed entries (non-empty label + image) survive — a malformed figure never becomes a broken image.
// Fail-closed, mirroring normalizeCitations.
export function normalizeFigures(payload: unknown): Figure[] {
  if (!Array.isArray(payload)) {
    return [];
  }
  return payload.flatMap((item) => {
    if (!isRecord(item)) {
      return [];
    }
    const label = typeof item.label === "string" ? item.label.trim() : "";
    const image = typeof item.image === "string" ? item.image.trim() : "";
    const caption = typeof item.caption === "string" ? item.caption.trim() : "";
    const title = typeof item.title === "string" ? item.title.trim() : "";
    if (!label || !image) {
      return [];
    }
    // block is the gateway's own placement. Accept only a non-negative integer: a float or a negative would
    // index nothing, and NaN would compare false against every block and silently orphan the figure.
    const block =
      typeof item.block === "number" && Number.isInteger(item.block) && item.block >= 0
        ? item.block
        : undefined;
    return [{ label, image, caption, ...(title ? { title } : {}), ...(block !== undefined ? { block } : {}) }];
  });
}

// normalizeEntities maps the gateway envelope's entities[] to the EntityRef[] the renderer matches
// in the prose. Only well-formed "case" entities survive (Phase 1); anything else is dropped so a
// malformed/unknown entity never becomes a clickable chip.
export function normalizeEntities(payload: unknown): EntityRef[] {
  if (!isRecord(payload) || !Array.isArray(payload.entities)) {
    return [];
  }
  return payload.entities.flatMap((item) => {
    if (!isRecord(item)) {
      return [];
    }
    const type = typeof item.type === "string" ? item.type : "";
    const ref = typeof item.ref === "string" ? item.ref : "";
    const label = typeof item.label === "string" ? item.label : "";
    if (type !== "case" || !ref || !label) {
      return [];
    }
    return [{ id: ref, kind: "case" as const, label }];
  });
}

export function normalizeCitations(payload: unknown) {
  if (!Array.isArray(payload)) {
    return [];
  }
  return payload.flatMap((item) => {
    if (!isRecord(item)) {
      return [];
    }
    const id = typeof item.id === "string" ? item.id : "";
    const label = typeof item.label === "string" ? item.label : "";
    const sourceType = typeof item.sourceType === "string"
      ? item.sourceType
      : typeof item.source_type === "string"
        ? item.source_type
        : "";
    if (!id || !label || !["salesforce", "manual", "sheet", "email"].includes(sourceType)) {
      return [];
    }
    return [{ id, label, sourceType: sourceType as "salesforce" | "manual" | "sheet" | "email" }];
  });
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

// stripMarkdownMarkup neutralizes the markdown the model tends to emit (ASPEN headings, bold) down to
// plain text. We deliberately do NOT render it as HTML — untrusted/generated text stays escaped
// (content-security.md §2); this just removes the markers so a valid answer isn't rejected outright.
function stripMarkdownMarkup(value: string): string {
  // Marker removal only — no whitespace trimming: the streaming delta path re-strips the growing
  // accumulation each token, and trimming would fuse adjacent tokens across the join. Bold BEFORE
  // italic so `**x**` isn't half-eaten. Single `_` is left alone (it appears mid-identifier, e.g.
  // Account_Name__c / part numbers).
  return value
    .replace(/(^|\n)\s{0,3}#{1,6}\s+/g, "$1")
    .replace(/\*\*([^*]+)\*\*/g, "$1")
    .replace(/__([^_]+)__/g, "$1")
    .replace(/\*([^*\n]+)\*/g, "$1")
    .replace(/\*\*/g, ""); // strip any stray/unpaired bold markers (e.g. an answer cut mid-`**bold`)
}

// cleanInline strips inline markdown markers from a single line/fragment and trims it. Structure is
// decided by parseAnswerBlocks; the text itself always lands in an escaped React text node (we never
// render generated markdown as HTML — content-security.md §2).
function cleanInline(value: string): string {
  return stripMarkdownMarkup(value).replace(/`/g, "").trim();
}

const CALLOUT_RE = /^\s*(worth checking|related|note|tip|reminder|blocker|important|safety|warning|caution|bottom line)\b[:\-—]?\s*(.*)$/i;
const ORDERED_RE = /^\s*\d+[.)]\s+(.*)$/;
const BULLET_RE = /^\s*[-*+]\s+(.*)$/;
const MAX_ANSWER_LINES = 400;
const MAX_ANSWER_BLOCKS = 40;

// parseAnswerBlocks turns the worker's structured-markdown reply into the designed answer card's typed
// blocks: the first paragraph is the summary (the bottom line), numbered/bulleted items become steps,
// labeled callouts ("Worth checking", "Safety") become note/escalation blocks, and any later prose
// becomes a note. It is deliberately forgiving of PARTIAL markdown so the live stream renders as it
// grows. Bounded (NASA): caps lines and emitted blocks so a runaway answer can't blow up rendering.
export function parseAnswerBlocks(markdown: string): StructuredAnswerBlock[] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: StructuredAnswerBlock[] = [];
  let para: string[] = [];
  let sawSummary = false;

  const flushPara = () => {
    const text = cleanInline(para.join(" "));
    para = [];
    if (text === "") {
      return;
    }
    if (!sawSummary) {
      blocks.push({ type: "summary", text });
      sawSummary = true;
    } else {
      blocks.push({ type: "note", text });
    }
  };

  const limit = Math.min(lines.length, MAX_ANSWER_LINES);
  for (let i = 0; i < limit && blocks.length < MAX_ANSWER_BLOCKS; i++) {
    const line = lines[i];
    if (line.trim() === "") {
      flushPara();
      continue;
    }
    // A Markdown horizontal rule (---, ***, ___) is a separator, not content: end the paragraph
    // and drop the line so it never renders as a stray "---" block.
    if (/^\s*([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
      flushPara();
      continue;
    }
    const callout = line.match(CALLOUT_RE);
    if (callout) {
      flushPara();
      const label = callout[1].charAt(0).toUpperCase() + callout[1].slice(1).toLowerCase();
      const rest = cleanInline(callout[2]);
      const type = /safety|warning|caution/i.test(callout[1]) ? "escalation" : "note";
      blocks.push({ type, title: label, text: rest || label });
      continue;
    }
    const item = line.match(ORDERED_RE) ?? line.match(BULLET_RE);
    if (item) {
      flushPara();
      const text = cleanInline(item[1]);
      if (text !== "") {
        blocks.push({ type: "step", text });
      }
      continue;
    }
    para.push(line);
  }
  flushPara();
  return blocks.slice(0, MAX_ANSWER_BLOCKS);
}

// tsvToMarkdownTable converts a tab-separated block (what Excel / Google Sheets place on the
// clipboard) into a Markdown table, so a pasted spreadsheet table keeps its structure instead of
// landing as raw tab-run text. Returns null when the paste isn't tabular (fewer than 2 rows, a single
// column, or ragged) so the browser's normal paste is left untouched.
export function tsvToMarkdownTable(text: string): string | null {
  const rows = text.replace(/\r\n/g, "\n").replace(/\n+$/, "").split("\n");
  if (rows.length < 2) {
    return null;
  }
  const grid = rows.map((row) => row.split("\t"));
  const cols = grid[0].length;
  if (cols < 2 || !grid.every((row) => row.length === cols)) {
    return null;
  }
  const escapeCell = (cell: string) => cell.trim().replace(/\|/g, "\\|");
  const toRow = (row: string[]) => `| ${row.map(escapeCell).join(" | ")} |`;
  const header = toRow(grid[0]);
  const separator = `| ${grid[0].map(() => "---").join(" | ")} |`;
  const body = grid.slice(1).map(toRow).join("\n");
  return `${header}\n${separator}\n${body}`;
}
