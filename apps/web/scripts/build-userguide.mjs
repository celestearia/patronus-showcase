// Build the standalone Field Service Engineer's guide from the SAME module the app renders.
//
// BUSINESS PURPOSE: the guide exists in two places — a modal in the app, and UserGuide/index.html, which
// an engineer opens from a file:// URL on a bench laptop with no server and no network. Writing the prose
// twice is what drifted before (the length control was documented as "S / M / L" for weeks while the app
// shipped Brief / Standard / Verbose), so this script makes the page a BUILD ARTEFACT of
// apps/web/src/userGuideContent.ts. Do not hand-edit UserGuide/index.html.
//
// It also mirrors the screenshots into apps/web/public/userguide/, which is how the in-app guide serves
// them: the content module stores paths relative to the standalone page (the one that must survive being
// opened straight off the disk), and the app rewrites them onto its own static route.
//
// CRITICALITY: LOW at runtime (nothing imports it), MEDIUM for documentation integrity — if it silently
// produced a page missing a section, an engineer would read an incomplete procedure. Every extraction
// below asserts rather than degrades.
//
// Run: node apps/web/scripts/build-userguide.mjs   (Node strips the .ts types natively; no bundler)
import { readFileSync, writeFileSync, mkdirSync, copyFileSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const webSrc = resolve(here, "..", "src");
const repoRoot = resolve(here, "..", "..", "..");
const guideDir = join(repoRoot, "UserGuide");
const publicDir = join(here, "..", "public", "userguide");

const { guideSections, guideStandfirst, guideTitle } = await import(join(webSrc, "userGuideContent.ts"));

// ── Screenshots: tracked placeholders, or the deployment's own ─────────────────────────────────────────
// UserGuide/screenshots/ (tracked) holds NEUTRAL placeholders. A deployment's real screenshots show its products
// and its corpus figures, so they live in UserGuide/screenshots.local/ (git-ignored) under the same names and
// are used — per file — when PATRONUS_DEPLOYMENT=local, the same opt-in as the vocabulary. shotFor returns the
// page-relative path the standalone page links and the absolute file the app mirrors; null when neither exists.
const useLocalShots = process.env.PATRONUS_DEPLOYMENT === "local";
function shotFor(src) {
  const file = src.replace(/^(\.\/)?screenshots\//, "");
  for (const dir of useLocalShots ? ["screenshots.local", "screenshots"] : ["screenshots"]) {
    if (existsSync(join(guideDir, dir, file))) {
      return { file, rel: `${dir}/${file}`, abs: join(guideDir, dir, file) };
    }
  }
  return null;
}

// ── CSS, taken from the app rather than re-authored ───────────────────────────────────────────────────
// The page has to be self-contained, so the rules are inlined; but they are SLICED OUT of styles.css so
// the two renderings cannot drift apart visually either. Content rules (.ug-p, .ug-table, .ug-aside …)
// are used as-is; the shell rules (.ug-scrim/.ug-dialog/.ug-split/.ug-nav/.ug-body) describe a modal and
// are overridden below, because here the guide is a document, not a dialog. The shell is emitted AFTER the
// component CSS: both carry the same specificity, so the override only wins by document order — reversing
// them renders the whole page inside a fixed, clipped scrim.
const styles = readFileSync(join(webSrc, "styles.css"), "utf8");

function sliceBlock(selector) {
  const start = styles.indexOf(selector + " {");
  if (start === -1) {
    throw new Error(`styles.css no longer contains "${selector} {" — the guide build cannot inline tokens`);
  }
  const end = styles.indexOf("\n}", start);
  if (end === -1) {
    throw new Error(`unterminated "${selector}" block in styles.css`);
  }
  return styles.slice(start, end + 2);
}

const GUIDE_CSS_MARKER = "/* ─── User guide ───";
const guideCssStart = styles.indexOf(GUIDE_CSS_MARKER);
if (guideCssStart === -1) {
  throw new Error("styles.css no longer contains the '─── User guide ───' marker — the guide build cannot inline its component CSS");
}
const guideComponentCss = styles.slice(guideCssStart);

const darkTokens = sliceBlock(":root");
const sunlightTokens = sliceBlock(':root[data-theme="sunlight"]');

// Page shell: the part that is genuinely page-only. Everything here is tokens from the blocks above.
const shellCss = `
/* ── Standalone page shell. The guide is a DOCUMENT here, so the modal shell rules above are overridden:
      no scrim, no fixed positioning, normal document flow, and the contents rail sticks beside the prose. */
* { box-sizing: border-box; }

html { color-scheme: dark; }
:root[data-theme="sunlight"] { color-scheme: light; }

body {
  margin: 0;
  background: var(--bg);
  color: var(--text);
  font-family: var(--font-sans);
  -webkit-font-smoothing: antialiased;
}

.skip {
  position: fixed;
  top: calc(-1 * var(--sp-12));
  left: var(--sp-4);
  z-index: 10;
  padding: var(--sp-3) var(--sp-5);
  border-radius: var(--radius-md);
  background: var(--surface-raised);
  color: var(--text-strong);
  font-size: 0.9rem;
  text-decoration: none;
  transition: top var(--dur-quick) var(--ease-out);
}

.skip:focus-visible { top: var(--sp-4); }

.page {
  max-width: 1120px;
  margin: 0 auto;
  padding: var(--sp-8) var(--sp-6) var(--sp-12);
}

.page-head {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-5);
  padding-bottom: var(--sp-6);
  margin-bottom: var(--sp-8);
  border-bottom: 1px solid var(--border);
}

.page-title {
  margin: 0;
  max-width: 44ch;
  color: var(--text-strong);
  font-size: clamp(1.5rem, 1.1rem + 1.6vw, 2.1rem);
  font-weight: 650;
  line-height: 1.22;
  letter-spacing: -0.015em;
}

.page-eyebrow {
  margin: 0 0 var(--sp-3);
  color: var(--accent-text);
  font-family: var(--font-mono);
  font-size: 0.78rem;
  letter-spacing: 0.06em;
  text-transform: uppercase;
}

.tbtn {
  flex: none;
  min-height: 44px;
  margin-left: auto;
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  color: var(--text);
  font: inherit;
  font-size: 0.85rem;
  cursor: pointer;
}

.tbtn:hover { background: var(--surface-raised); }

.tbtn:focus-visible,
.skip:focus-visible,
a:focus-visible {
  outline: 2px solid var(--accent-text);
  outline-offset: 2px;
  border-radius: 4px;
}

/* Override the modal shell: the dialog becomes the page body. */
.ug-scrim {
  position: static;
  display: block;
  padding: 0;
  background: none;
  backdrop-filter: none;
  animation: none;
}

.ug-dialog {
  display: block;
  width: auto;
  height: auto;
  max-height: none;
  overflow: visible;
  border: 0;
  border-radius: 0;
  background: none;
  box-shadow: none;
  animation: none;
}

.ug-split {
  display: grid;
  grid-template-columns: 236px minmax(0, 1fr);
  gap: var(--sp-9);
  align-items: start;
}

.ug-nav {
  position: sticky;
  top: var(--sp-6);
  overflow: visible;
  max-height: none;
  padding: var(--sp-4);
  border: 1px solid var(--border);
  border-right: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface);
}

.ug-nav-link {
  text-decoration: none;
}

.ug-body {
  overflow: visible;
  padding: 0;
}

.page-foot {
  margin-top: var(--sp-10);
  padding-top: var(--sp-6);
  border-top: 1px solid var(--border);
  color: var(--text-muted);
  font-size: 0.84rem;
  line-height: 1.6;
}

@media (max-width: 860px) {
  .ug-split { grid-template-columns: minmax(0, 1fr); gap: var(--sp-7); }
  .ug-nav { position: static; }
  .page { padding: var(--sp-6) var(--sp-5) var(--sp-10); }
}

@media (prefers-reduced-motion: reduce) {
  .skip { transition: none; }
}
`;

// ── HTML ──────────────────────────────────────────────────────────────────────────────────────────────
const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const attr = (s) => esc(s).replace(/"/g, "&quot;");
const pad2 = (n) => String(n).padStart(2, "0");

function renderBlock(block) {
  switch (block.kind) {
    case "prose":
      return `<p class="ug-p">${esc(block.text)}</p>`;
    case "subheading":
      return `<h3 class="ug-h4">${esc(block.text)}</h3>`;
    case "list":
      return `<ul class="ug-list">${block.items.map((i) => `<li>${esc(i)}</li>`).join("")}</ul>`;
    case "examples":
      return `<ul class="ug-examples">${block.items.map((i) => `<li><q>${esc(i)}</q></li>`).join("")}</ul>`;
    case "figure":
      return (
        `<figure class="ug-figure"><img src="${attr(shotFor(block.src)?.rel ?? block.src)}" alt="${attr(block.alt)}" loading="lazy" decoding="async">` +
        (block.caption ? `<figcaption>${esc(block.caption)}</figcaption>` : "") +
        `</figure>`
      );
    case "table":
      return (
        `<div class="ug-table-wrap"><table class="ug-table"><thead><tr>` +
        block.columns.map((c) => `<th scope="col">${esc(c)}</th>`).join("") +
        `</tr></thead><tbody>` +
        block.rows
          .map(
            (row) =>
              `<tr>` +
              row
                .map((cell, index) =>
                  index === 0 ? `<th scope="row">${esc(cell)}</th>` : `<td>${esc(cell)}</td>`
                )
                .join("") +
              `</tr>`
          )
          .join("") +
        `</tbody></table></div>`
      );
    case "aside":
      return (
        `<aside class="ug-aside ug-aside-${attr(block.tone)}">` +
        `<p class="ug-aside-title">${esc(block.title)}</p>` +
        `<p class="ug-aside-text">${esc(block.text)}</p></aside>`
      );
    case "keys":
      return (
        `<div class="ug-table-wrap"><table class="ug-table ug-keys"><thead><tr>` +
        `<th scope="col">Key</th><th scope="col">Does</th></tr></thead><tbody>` +
        block.rows
          .map((row) => `<tr><th scope="row"><kbd>${esc(row.keys)}</kbd></th><td>${esc(row.does)}</td></tr>`)
          .join("") +
        `</tbody></table></div>`
      );
    default:
      // A new block kind must be taught to BOTH renderers; failing here is how we find out.
      throw new Error(`build-userguide: unhandled block kind "${block.kind}" — teach it to this generator`);
  }
}

const nav = guideSections
  .map(
    (section, index) =>
      `<li><a class="ug-nav-link" href="#${attr(section.id)}">` +
      `<span class="ug-nav-num" aria-hidden="true">${pad2(index + 1)}</span>${esc(section.nav)}</a></li>`
  )
  .join("\n          ");

const body = guideSections
  .map(
    (section, index) =>
      `<section class="ug-section" id="${attr(section.id)}" aria-labelledby="${attr(section.id)}-h">\n` +
      `          <h2 class="ug-section-title" id="${attr(section.id)}-h">` +
      `<span class="ug-section-num" aria-hidden="true">${pad2(index + 1)}</span>${esc(section.title)}</h2>\n          ` +
      section.blocks.map(renderBlock).join("\n          ") +
      `\n        </section>`
  )
  .join("\n\n        ");

const html = `<!doctype html>
<html lang="en" data-theme="">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Patronus — Field Service Engineer's Guide</title>
<!-- GENERATED by apps/web/scripts/build-userguide.mjs from apps/web/src/userGuideContent.ts.
     Do not edit this file: the next build overwrites it. Change the content module instead. -->
<style>
/* Tokens, sliced out of apps/web/src/styles.css at build time. Inlined because this page must open from
   a file:// URL with no server; sliced rather than copied so the palette cannot drift. */
${darkTokens}

${sunlightTokens}

/* Component CSS for the guide itself, sliced from the same stylesheet the app uses. */
${guideComponentCss}
${shellCss}
</style>
</head>
<body>
<a class="skip" href="#guide">Skip to the guide</a>
<div class="page">
  <header class="page-head">
    <div>
      <p class="page-eyebrow">Patronus · Field Service Engineer's guide</p>
      <h1 class="page-title">${esc(guideTitle)}</h1>
    </div>
    <button type="button" class="tbtn" id="theme" aria-pressed="false">☀ Sunlight</button>
  </header>

  <div class="ug-scrim">
    <div class="ug-dialog">
      <div class="ug-split">
        <nav class="ug-nav" aria-label="Contents">
          <ol class="ug-nav-list">
          ${nav}
          </ol>
        </nav>

        <main class="ug-body" id="guide">
          <p class="ug-standfirst">${esc(guideStandfirst)}</p>

          ${body}

          <footer class="page-foot">
            Patronus: local, private, grounded. This guide ships with the application; the same text is in
            the app itself — click the Patronus mark at the top left, or press ⌘K and choose User guide.
          </footer>
        </main>
      </div>
    </div>
  </div>
</div>
<script>
// Theme: follow the OS by default, let the reader override, remember the choice. The button reflects state
// via aria-pressed so it is announced correctly rather than just looking different.
(function () {
  var root = document.documentElement, btn = document.getElementById("theme");
  var KEY = "patronus.guide.theme";
  function apply(light) {
    root.setAttribute("data-theme", light ? "sunlight" : "");
    btn.setAttribute("aria-pressed", String(light));
    btn.innerHTML = light ? "☾ Night" : "☀ Sunlight";
  }
  var saved = null;
  try { saved = localStorage.getItem(KEY); } catch (e) { /* private window: fall back to the OS */ }
  apply(saved === null ? window.matchMedia("(prefers-color-scheme: light)").matches : saved === "sunlight");
  btn.addEventListener("click", function () {
    var light = btn.getAttribute("aria-pressed") !== "true";
    apply(light);
    try { localStorage.setItem(KEY, light ? "sunlight" : "dark"); } catch (e) { /* nothing to remember */ }
  });
})();
</script>
</body>
</html>
`;

writeFileSync(join(guideDir, "index.html"), html, "utf8");

// Every figure the content references must exist, or the page ships a broken image. Then mirror the file each
// figure actually uses to where the app serves it from, under the name the app asks for.
const missing = [];
const used = new Map();
for (const section of guideSections) {
  for (const block of section.blocks) {
    if (block.kind === "figure") {
      const shot = shotFor(block.src);
      if (shot) {
        used.set(shot.file, shot.abs);
      } else {
        missing.push(`${section.id}: ${block.src}`);
      }
    }
  }
}
if (missing.length > 0) {
  throw new Error(`build-userguide: these figures have no file in UserGuide/screenshots:\n  ${missing.join("\n  ")}`);
}
mkdirSync(publicDir, { recursive: true });
for (const [file, abs] of used) {
  copyFileSync(abs, join(publicDir, file));
}
const shots = [...used.keys()];

const blocks = guideSections.reduce((n, s) => n + s.blocks.length, 0);
console.log(
  `UserGuide/index.html written — ${guideSections.length} sections, ${blocks} blocks, ` +
    `${Math.round(html.length / 1024)}KB; ${shots.length} screenshots mirrored to apps/web/public/userguide/ (${useLocalShots ? "local where present" : "placeholders"})`
);
