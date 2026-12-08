// Business Purpose: give a test a clean app storage without also re-arming first-run UI.
// Criticality Level: [LOW] — test support only.
// Interconnections & Dependencies: GuidedTour's TOUR_SEEN_KEY; used by the App-level test files.

import { TOUR_SEEN_KEY } from "../GuidedTour";

/**
 * Clear persisted app state, then restore the flags a test never means to reset.
 *
 * A bare `localStorage.clear()` also clears the guided tour's "seen" flag, which re-arms the first-run
 * tour and mounts a modal over the app the test is trying to exercise. The shared setup seeds that flag,
 * but a test file's own `beforeEach` runs AFTER the setup's, so clearing there silently undoes it. Use
 * this instead of `clear()` in any test that wants a fresh workspace rather than a fresh first run.
 */
export function resetAppStorage(): void {
  window.localStorage.clear();
  window.localStorage.setItem(TOUR_SEEN_KEY, "1");
}
