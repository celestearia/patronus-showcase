// Capture the README screenshots from a running OpenFlexure demo instance (see README.md in this folder).
//
// BUSINESS PURPOSE: the showcase shows Patronus answering real questions over public documentation. This drives
// the real app in a real browser — sign in, ask, wait for the grounded answer, frame it, capture — so the
// screenshots are reproducible rather than hand-made.
//
// Usage: PW_PATH=<path to a playwright package> DEMO_USER=… DEMO_PASSWORD=… node capture.mjs <outdir>
// Drives the installed Google Chrome (Playwright's "chrome" channel), so no browser download is needed.
// CRITICALITY: LOW (demo tooling). DEPENDENCIES: playwright, Google Chrome, the demo instance on :5173.
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PW_PATH);
const out = process.argv[2];
const { DEMO_USER: user, DEMO_PASSWORD: password } = process.env;
if (!out || !user || !password) {
  console.error("usage: PW_PATH=… DEMO_USER=… DEMO_PASSWORD=… node capture.mjs <outdir>");
  process.exit(2);
}

const browser = await chromium.launch({ channel: "chrome" });
const page = await browser.newPage({ viewport: { width: 1512, height: 1100 }, deviceScaleFactor: 2, colorScheme: "dark" });
const badges = () => page.evaluate(() => (document.body.innerText.match(/CONFIDENCE/g) || []).length);

async function shot(name) {
  await page.waitForTimeout(1200);
  await page.screenshot({ path: `${out}/${name}.png` });
  console.log("captured", name);
}

// Scroll so the newest answer's header sits just below the pinned (sticky) question.
async function showAnswerStart() {
  await page.waitForTimeout(1500); // let the app's own follow-the-stream scrolling finish first
  await page.evaluate(() => {
    const found = [...document.querySelectorAll("*")].filter(
      (e) => e.childElementCount === 0 && /CONFIDENCE/.test(e.textContent || "")
    );
    const badge = found[found.length - 1];
    let box = badge && badge.parentElement;
    while (box && !(box.scrollHeight > box.clientHeight + 10 && /(auto|scroll)/.test(getComputedStyle(box).overflowY))) {
      box = box.parentElement;
    }
    if (box) box.scrollTop += badge.getBoundingClientRect().top - box.getBoundingClientRect().top - 230;
  });
}

async function ask(question) {
  const before = await badges();
  await page.locator('[contenteditable="true"]').first().click();
  await page.keyboard.type(question);
  await page.keyboard.press("Enter");
  await page.waitForFunction(
    (n) =>
      (document.body.innerText.match(/CONFIDENCE/g) || []).length > n &&
      !/SEARCHING|WRITING|READING|THINKING/.test(document.body.innerText),
    before,
    { timeout: 300000, polling: 1000 }
  );
  await showAnswerStart();
}

async function newConversation() {
  const close = page.getByRole("button", { name: "Close panel" });
  if (await close.count()) await close.first().click();
  await page.getByRole("button", { name: "New conversation" }).first().click();
  await page.waitForTimeout(500);
}

await page.goto("http://127.0.0.1:5173/");
await page.locator("#auth-identifier").fill(user);
await page.locator('input[type="password"]').fill(password);
await page.locator('button[type="submit"]').click();
await page.waitForTimeout(2000);
const skip = page.getByRole("button", { name: /skip tour/i });
if (await skip.count()) await skip.first().click();
const banner = page.getByRole("button", { name: "Dismiss profile setup prompt" });
if (await banner.count()) await banner.click();

await shot("01-ask");
await ask("How do I assemble the actuators?");
await shot("02-grounded-procedure");
await newConversation();
await ask("How do I wire the illumination LED to the Sangaboard?");
await shot("03-canvas-spotlight");
await newConversation();
await page.getByRole("button", { name: "Switch to sunlight high-contrast theme" }).click();
await ask("The Viton O-rings keep breaking when I fit them to the actuators. What am I doing wrong?");
await shot("04-troubleshooting-sunlight");
await page.getByRole("button", { name: "Switch to dark theme" }).click();
await page.keyboard.press("Meta+k");
await page.waitForTimeout(600);
await shot("05-command-palette");
await browser.close();
