import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { forwardRef } from "react";
import { afterEach, beforeEach, vi } from "vitest";

// The Admin operator console is a real xterm.js PTY terminal — it needs a canvas + an EventSource to a
// live gateway. Stub it everywhere so component tests stay hermetic (the terminal itself is covered by the
// Go PTY tests). Any test that needs the real one can vi.unmock("./AdminShell").
vi.mock("../AdminShell", () => ({ AdminShell: forwardRef(() => null) }));

// Node 22+ (here v26) ships an experimental global `localStorage` that is inert without
// --localstorage-file; under vitest's jsdom environment it shadows jsdom's storage and leaves
// `window.localStorage` unusable, so the app's session persistence throws in tests. Install a
// small in-memory Storage so tests exercise the real persistence code path.
function createMemoryStorage(): Storage {
  const store = new Map<string, string>();
  return {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.has(key) ? store.get(key)! : null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(key, String(value));
    }
  } as Storage;
}

const memoryStorage = createMemoryStorage();
Object.defineProperty(window, "localStorage", { value: memoryStorage, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: memoryStorage, configurable: true });

// Tear down in ONE hook, and in THIS ORDER — it is load-bearing.
//
// cleanup() first: without it each render(<App/>) stacks another tree in document.body, so any two
// tests surfacing the same text collide (getByText finds duplicates).
//
// memoryStorage.clear() second, and only AFTER the unmount. The storage above is module-scoped, so a
// test inherits whatever the previous one persisted — session ids, threads, dismissed banners — which
// is an order-dependent contamination vector (a couple of files had already grown their own
// localStorage.clear() to work around it). Splitting these across two afterEach hooks does NOT work:
// vitest runs afterEach in REVERSE registration order, so a separately-registered clear() runs BEFORE
// cleanup(), the unmount then persists the stale conversation list straight back into storage, and the
// next test boots restoring another test's thread. That is exactly the leak this ordering fixes.
afterEach(() => {
  cleanup();
  memoryStorage.clear();
});

// The guided tour opens on FIRST open, which — with storage cleared between tests — is every test. Left
// alone it mounts a modal over every App render, so 251 tests would be exercising the app with an overlay
// on top and none of them would be testing the steady state. Seed it as already-seen here; the tour's own
// tests clear the flag to opt back in.
beforeEach(() => {
  memoryStorage.setItem("patronus.tour.seen.v1", "1");
});

// The Lexical composer (a contenteditable) commits selection by scrolling it into view, which reads layout
// geometry off a Range — and jsdom's Range implements no layout, so getBoundingClientRect is missing and the
// commit throws. Provide inert rects so the editor's selection/scroll logic runs in component tests. (The real
// geometry only matters in a browser; here every rect is empty, which is fine — nothing asserts on pixels.)
if (typeof Range !== "undefined" && !Range.prototype.getBoundingClientRect) {
  const emptyRect: DOMRect = {
    x: 0, y: 0, width: 0, height: 0, top: 0, right: 0, bottom: 0, left: 0, toJSON() { return {}; }
  };
  Range.prototype.getBoundingClientRect = () => emptyRect;
  Range.prototype.getClientRects = () => {
    const list = [emptyRect];
    return Object.assign(list, { item: (i: number) => list[i] ?? null }) as unknown as DOMRectList;
  };
}
