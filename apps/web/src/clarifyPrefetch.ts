// Speculative prefetch for the clarify card.
//
// BUSINESS PURPOSE: when Patronus answers "I'm not sure which instrument — pick one", the FSE reads the card
// and decides while the model is idle. We use that idle time: fetch the instrument-specific answer for each
// option in the BACKGROUND, highest-match first, and cache it so the pick renders instantly. The local model
// serialises generations on one GPU, so we fetch ONE at a time in relevance order — the most-likely pick is
// ready first. A pick that lands before its answer is ready shows a "working" state and resolves the moment
// its own fetch completes; the moment a pick is made, every OTHER option's speculation is abandoned (a pick
// means "I only care about this one now"). "Other" disposes the whole batch.
//
// This module is deliberately React-agnostic: all the async orchestration + cancellation lives here behind a
// small controller so it can be tested adversarially without a DOM. The React layer supplies `fetchOne`
// (a buffered /api/chat call) and an `onChange` to refresh the chip badges.

export type PrefetchStatus = "queued" | "fetching" | "ready" | "error";

export interface PrefetchController<T> {
  // Current status of an option. Unknown options report "queued" (never started).
  status(option: string): PrefetchStatus;
  // Convenience: is this option's answer already buffered and ready to render instantly?
  ready(option: string): boolean;
  // Synchronous read of a ready answer — lets the click handler splice in the SAME frame with zero microtask
  // lag (pick() would defer behind a Promise). undefined unless status(option) === "ready".
  get(option: string): T | undefined;
  // The FSE picked this option. Resolves with the buffered answer — instantly if ready, otherwise once its
  // fetch completes (all other options are abandoned). Rejects only if the fetch errors or the batch is
  // disposed before it resolves; the caller treats a rejection as "fall back to a normal send".
  pick(option: string): Promise<T>;
  // Abort everything and release. Idempotent. Any in-flight pick promise rejects.
  dispose(): void;
}

export interface PrefetchDeps<T> {
  options: string[]; // relevance order, best match first
  fetchOne: (option: string, signal: AbortSignal) => Promise<T>;
  onChange?: () => void; // fired on every status change so the UI can refresh chip badges
}

type Settler<T> = (outcome: { ok: true; value: T } | { ok: false; err: unknown }) => void;

const DISPOSED = Symbol("clarify-prefetch-disposed");

export function createClarifyPrefetch<T>(deps: PrefetchDeps<T>): PrefetchController<T> {
  const { options, fetchOne, onChange } = deps;
  const statusOf = new Map<string, PrefetchStatus>();
  const results = new Map<string, T>();
  const waiters = new Map<string, Settler<T>[]>();
  for (const option of options) {
    statusOf.set(option, "queued");
  }

  let disposed = false;
  let picked: string | null = null; // once set, only this option is fetched; others are abandoned
  let currentOption: string | null = null; // the single in-flight fetch, if any
  let currentAbort: AbortController | null = null;

  const emit = () => onChange?.();

  function settle(option: string, outcome: { ok: true; value: T } | { ok: false; err: unknown }) {
    const list = waiters.get(option);
    if (!list) {
      return;
    }
    waiters.delete(option);
    for (const w of list) {
      w(outcome);
    }
  }

  // The next option to fetch. Before a pick: the first still-queued option in relevance order. After a pick:
  // ONLY the picked option (and only while it still needs fetching) — every other option is abandoned.
  function nextOption(): string | null {
    if (picked !== null) {
      return statusOf.get(picked) === "queued" ? picked : null;
    }
    for (const option of options) {
      if (statusOf.get(option) === "queued") {
        return option;
      }
    }
    return null;
  }

  // Self-driving serial runner: fetches one option to completion, then pulls the next. The `currentOption`
  // guard makes it reentrant-safe — a second run() while one is in flight is a no-op; the in-flight fetch's
  // completion (or abort) calls run() again to continue the chain.
  function run(): void {
    if (disposed || currentOption !== null) {
      return;
    }
    const option = nextOption();
    if (option === null) {
      return;
    }
    currentOption = option;
    currentAbort = new AbortController();
    statusOf.set(option, "fetching");
    emit();
    const abort = currentAbort;
    fetchOne(option, abort.signal).then(
      (value) => {
        currentOption = null;
        currentAbort = null;
        if (disposed) {
          return;
        }
        results.set(option, value);
        statusOf.set(option, "ready");
        emit();
        settle(option, { ok: true, value });
        run();
      },
      (err) => {
        currentOption = null;
        currentAbort = null;
        if (disposed) {
          return;
        }
        if (abort.signal.aborted) {
          // Pre-empted (a pick abandoned this unpicked option). Leave it queued but do not surface an error —
          // nextOption() won't return it again while `picked` is set, so it simply drops out of the run chain.
          statusOf.set(option, "queued");
          emit();
          run();
          return;
        }
        statusOf.set(option, "error");
        emit();
        settle(option, { ok: false, err });
        run();
      }
    );
  }

  // Kick off speculation on the next tick so the caller can wire onChange first. Guarded by `disposed`.
  Promise.resolve().then(() => run());

  return {
    status(option) {
      return statusOf.get(option) ?? "queued";
    },
    ready(option) {
      return statusOf.get(option) === "ready";
    },
    get(option) {
      return statusOf.get(option) === "ready" ? results.get(option) : undefined;
    },
    pick(option) {
      if (disposed) {
        return Promise.reject(DISPOSED);
      }
      picked = option;
      const current = statusOf.get(option) ?? "queued";
      if (current === "ready") {
        return Promise.resolve(results.get(option) as T);
      }
      if (current === "error") {
        return Promise.reject(new Error("prefetch failed"));
      }
      // Not ready. If a DIFFERENT option is in flight, abort it so the model turns to the pick immediately;
      // its rejection handler will call run(), which now fetches only `option`. If the picked option is
      // already the in-flight one, let it finish. If nothing is running, start the chain.
      const promise = new Promise<T>((resolve, reject) => {
        const list = waiters.get(option) ?? [];
        list.push((outcome) => (outcome.ok ? resolve(outcome.value) : reject(outcome.err)));
        waiters.set(option, list);
      });
      if (currentOption !== null && currentOption !== option) {
        currentAbort?.abort();
      } else if (currentOption === null) {
        run();
      }
      return promise;
    },
    dispose() {
      if (disposed) {
        return;
      }
      disposed = true;
      currentAbort?.abort();
      currentOption = null;
      currentAbort = null;
      for (const [, list] of waiters) {
        for (const w of list) {
          w({ ok: false, err: DISPOSED });
        }
      }
      waiters.clear();
      // Release the buffered answers so the JS engine can reclaim them immediately (each holds a full answer
      // payload). status() falls back to "queued" for cleared entries, which is correct for a dead batch.
      results.clear();
      statusOf.clear();
    }
  };
}

// Sentinel a caller can identity-check to tell "the batch was disposed" apart from a real fetch error.
export const PREFETCH_DISPOSED = DISPOSED;
