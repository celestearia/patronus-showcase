// Editable email-draft card — the compose surface for a grounded "Draft email" turn.
//
// BUSINESS PURPOSE: an email_draft answer comes back as prose beginning with a "Subject:" line, grounded in
// the referenced case's facts and referencing step figures inline as [Figure N]. This card parses it into
// editable To / Subject fields + a Message that PREVIEWS the body with the referenced screenshots rendered
// inline (Edit toggles to the raw text), then copies or opens in the mail client. Adapted from the
// FSE-Workbench DraftingDrawer, but editable + figure-aware.
// CRITICALITY: MED (a review-before-send surface; never sends — mailto hands off to the engineer's client).
// Self-contained: takes the flattened source text + the answer's figures (no App import cycle).
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Copy, Envelope, RotateCcw, Send } from "./icons";
import { FigureReticleViewer } from "./FigureReticleViewer";
import type { Figure } from "./types";

// FIGURE_MARKER matches an inline [Figure N] reference the email persona places at the step it illustrates.
const figureMarker = () => /\[Figure \d+\]/g;

// parseDraft splits a drafted email into a subject (first "Subject:" line) and the body (the remainder). A
// draft without an explicit Subject line falls back to an empty subject + the whole text as the body.
function parseDraft(source: string): { subject: string; body: string } {
  const lines = source.split("\n");
  const idx = lines.findIndex((line) => /^\s*subject:\s*/i.test(line));
  if (idx === -1) {
    return { subject: "", body: source.trim() };
  }
  const subject = lines[idx].replace(/^\s*subject:\s*/i, "").trim();
  const body = lines.slice(idx + 1).join("\n").replace(/^\s+/, "");
  return { subject, body };
}

// stripMarkers removes [Figure N] tokens (and the whitespace they leave) for the plain-text copy / mailto — a
// mail client can't render a literal "[Figure 1]" token; the images ride along inline in the preview and as
// attachments the engineer inserts when composing.
function stripMarkers(text: string): string {
  return text
    .replace(/[ \t]*\[Figure \d+\]/g, "")
    .replace(/[ \t]{2,}/g, " ")
    .replace(/[ \t]+\n/g, "\n")
    .trim();
}

const assetUrl = (image: string) => `/api/asset?name=${encodeURIComponent(image)}`;

// DraftFigure renders a draft screenshot as a click-to-enlarge button opening the SAME lightbox as the answer
// card (FigureReticleViewer), so an FSE can inspect a referenced or "Also available" figure at full size. It
// keeps the caller's draft-specific class on the <img> so the card layout is unchanged; only the click-to-zoom
// (and keyboard focus) is added. Regression fix: these figures previously rendered as bare, non-clickable imgs.
function DraftFigure({ figure, className }: { figure: Figure; className?: string }) {
  const [zoomed, setZoomed] = useState(false);
  return (
    <>
      <button type="button" className="draft-fig-open" onClick={() => setZoomed(true)} aria-label={`Enlarge ${figure.label}`}>
        <img className={className} src={assetUrl(figure.image)} alt={figure.caption || figure.label} loading="lazy" />
      </button>
      {zoomed ? <FigureReticleViewer figure={figure} containerMode="modal" onClose={() => setZoomed(false)} /> : null}
    </>
  );
}

// splitBody breaks the body at each [Figure N] marker into (text-before, figure-at-marker) segments — the
// shared basis for both the inline preview and the rich (image-embedded) copy. A sentence punctuation mark
// right after a marker is pulled onto the pre-image text so it does not orphan after the block image
// ("…window [Figure 2]." → "…window." then the image). The final segment carries the trailing text (no figure).
type bodySegment = { text: string; figure?: Figure };
function splitBody(body: string, byLabel: Map<string, Figure>): bodySegment[] {
  const segments: bodySegment[] = [];
  const re = figureMarker();
  let last = 0;
  let match: RegExpExecArray | null;
  while ((match = re.exec(body)) !== null) {
    let end = match.index + match[0].length;
    let trailer = "";
    const next = body[end];
    if (next && ".,;:!?".includes(next)) {
      trailer = next;
      end += 1;
    }
    let text = body.slice(last, match.index);
    if (trailer) {
      text = text.replace(/[ \t]+$/, "") + trailer;
    }
    segments.push({ text, figure: byLabel.get(match[0].slice(1, -1)) }); // "[Figure 1]" -> "Figure 1"
    last = end;
  }
  segments.push({ text: body.slice(last) });
  return segments;
}

// bodyToNodes renders the body with each referenced figure inline at its marker; text keeps its line breaks
// via the preview container's white-space: pre-wrap.
function bodyToNodes(body: string, byLabel: Map<string, Figure>): ReactNode[] {
  const nodes: ReactNode[] = [];
  let key = 0;
  for (const segment of splitBody(body, byLabel)) {
    if (segment.text) {
      nodes.push(<span key={key++}>{segment.text}</span>);
    }
    if (segment.figure) {
      nodes.push(<DraftFigure key={key++} figure={segment.figure} className="draft-inline-fig" />);
    }
  }
  return nodes;
}

function escapeHtml(text: string): string {
  return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
}

// toDataUri fetches an image and returns it as a base64 data: URI (null on any failure), so a copied email
// EMBEDS its screenshots — a /api/asset URL would not resolve for the recipient's mail client.
async function toDataUri(url: string): Promise<string | null> {
  try {
    const response = await fetch(url);
    if (!response.ok) {
      return null;
    }
    const blob = await response.blob();
    return await new Promise<string | null>((resolve) => {
      const reader = new FileReader();
      reader.onloadend = () => resolve(typeof reader.result === "string" ? reader.result : null);
      reader.onerror = () => resolve(null);
      reader.readAsDataURL(blob);
    });
  } catch {
    return null;
  }
}

// buildRichEmailHtml renders the draft as HTML with each referenced figure embedded inline as a data: URI, so
// pasting into a mail client keeps the images. A figure whose bytes can't be fetched is simply omitted.
export async function buildRichEmailHtml(subject: string, body: string, byLabel: Map<string, Figure>): Promise<string> {
  const segments = splitBody(body, byLabel);
  const dataByImage = new Map<string, string>();
  for (const segment of segments) {
    if (segment.figure && !dataByImage.has(segment.figure.image)) {
      const uri = await toDataUri(assetUrl(segment.figure.image));
      if (uri) {
        dataByImage.set(segment.figure.image, uri);
      }
    }
  }
  let html = "";
  for (const segment of segments) {
    html += escapeHtml(segment.text).replace(/\n/g, "<br>");
    const uri = segment.figure && dataByImage.get(segment.figure.image);
    if (uri) {
      const alt = escapeHtml(segment.figure!.caption || segment.figure!.label);
      html += `<br><img src="${uri}" alt="${alt}" style="max-width:560px;display:block;margin:8px 0" /><br>`;
    }
  }
  return `<div>Subject: ${escapeHtml(subject)}<br><br>${html}</div>`;
}

export function DraftEmailCard(props: {
  sourceText: string;
  versionId: string;
  figures?: Figure[];
  onCopy: (text: string) => void;
  onRegenerate?: () => void;
}) {
  const [to, setTo] = useState("");
  // Seed Subject/Body from the draft on the FIRST render (a lazy initializer, so no empty flash before an
  // effect runs); the effect below re-seeds them when a Regenerate swaps in a new version.
  const [subject, setSubject] = useState(() => parseDraft(props.sourceText).subject);
  const [body, setBody] = useState(() => parseDraft(props.sourceText).body);
  const [copied, setCopied] = useState(false);
  const [editing, setEditing] = useState(false);

  // Re-seed the editable fields whenever the underlying draft changes (a Regenerate produces a new version id).
  // `to` is intentionally NOT reset — the engineer's recipient survives a regenerate.
  useEffect(() => {
    const parsed = parseDraft(props.sourceText);
    setSubject(parsed.subject);
    setBody(parsed.body);
  }, [props.versionId, props.sourceText]);

  // Clear the transient "Copied" state on unmount so a pending timer never fires into a gone component.
  useEffect(() => () => setCopied(false), []);

  const figures = props.figures ?? [];
  const byLabel = useMemo(() => new Map(figures.map((figure) => [figure.label, figure])), [figures]);
  // Which figures the body references inline vs. the rest (offered as attachments below).
  const referenced = useMemo(() => {
    const set = new Set<string>();
    for (const match of body.matchAll(figureMarker())) {
      set.add(match[0].slice(1, -1));
    }
    return set;
  }, [body]);
  const attachments = figures.filter((figure) => !referenced.has(figure.label));

  const cleanBody = stripMarkers(body); // markers out of the actual sent/copied text
  const formatted = `Subject: ${subject}\n\n${cleanBody}`;
  const mailto = `mailto:${encodeURIComponent(to)}?subject=${encodeURIComponent(subject)}&body=${encodeURIComponent(cleanBody)}`;

  const copy = async () => {
    // Rich copy: HTML with the referenced figures embedded inline (data: URIs), so a paste into the mail client
    // keeps the images. Plain text (markers stripped) rides along as the alternate flavor + the fallback for a
    // draft with no inline images or a browser without the async ClipboardItem API.
    let richCopied = false;
    if (referenced.size > 0 && typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
      try {
        const html = await buildRichEmailHtml(subject, body, byLabel);
        await navigator.clipboard.write([
          new ClipboardItem({
            "text/html": new Blob([html], { type: "text/html" }),
            "text/plain": new Blob([formatted], { type: "text/plain" }),
          }),
        ]);
        richCopied = true;
      } catch {
        richCopied = false;
      }
    }
    if (!richCopied) {
      props.onCopy(formatted);
    }
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2000);
  };

  return (
    <div className="draft-email">
      <div className="draft-note" role="note">
        <Envelope size={15} className="draft-note-icon" />
        Draft email — verify the facts and recipient before sending.
      </div>
      <div className="draft-fields">
        <label className="draft-field">
          <span className="draft-label">To</span>
          <input
            type="email"
            className="draft-input"
            value={to}
            onChange={(event) => setTo(event.target.value)}
            placeholder="recipient@customer.com"
            autoComplete="off"
          />
        </label>
        <label className="draft-field">
          <span className="draft-label">Subject</span>
          <input
            type="text"
            className="draft-input"
            value={subject}
            onChange={(event) => setSubject(event.target.value)}
          />
        </label>
        <div className="draft-field">
          <span className="draft-label">
            Message
            <button type="button" className="draft-edit-toggle" onClick={() => setEditing((value) => !value)}>
              {editing ? "Preview" : "Edit"}
            </button>
          </span>
          {editing ? (
            <textarea
              className="draft-body"
              rows={10}
              aria-label="Message"
              value={body}
              onChange={(event) => setBody(event.target.value)}
            />
          ) : (
            <div className="draft-body-preview" aria-label="Message preview">{bodyToNodes(body, byLabel)}</div>
          )}
        </div>
      </div>
      {attachments.length > 0 ? (
        <div className="draft-attachments">
          <span className="draft-label">Also available · {attachments.length}</span>
          <ul className="draft-attach-grid">
            {attachments.map((figure, index) => (
              <li className="draft-attach" key={`${figure.label}-${index}`}>
                <DraftFigure figure={figure} />
                <span className="draft-attach-cap">{figure.caption ? figure.caption.slice(0, 72) : figure.label}</span>
              </li>
            ))}
          </ul>
          <p className="draft-attach-hint">Not referenced in the body — save and attach if you need them.</p>
        </div>
      ) : null}
      <div className="draft-actions">
        <button type="button" className="draft-btn" onClick={() => void copy()} aria-live="polite">
          <Copy size={15} />
          {copied ? "Copied" : "Copy"}
        </button>
        <a className="draft-btn" href={mailto} aria-label="Open this draft in your mail client">
          <Send size={15} />
          Open in Mail
        </a>
        {props.onRegenerate ? (
          <button type="button" className="draft-btn draft-btn-ghost" onClick={props.onRegenerate}>
            <RotateCcw size={15} />
            Regenerate
          </button>
        ) : null}
      </div>
    </div>
  );
}
