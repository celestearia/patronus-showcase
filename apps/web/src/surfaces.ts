// surfaces.ts — the Chat/Admin surface state machine.
//
// BUSINESS PURPOSE: Model the two-surface boundary (design/architecture/two-surface-frontend.md) as a
// pure, testable reducer. Keeping the transition logic here (mirroring panels.ts) keeps App's render
// free of ad-hoc surface booleans.
//
// IT SHRANK WITH ADR-0017, and the absence is the design. It used to carry an `escalating` flag and
// three actions for the passcode modal's lifecycle — escalated, cancelEscalation, elevationExpired —
// because entering Admin meant acquiring a 30-minute elevation that could also lapse underneath the
// operator. Admin access is now a property of the signed-in account, so there is nothing to acquire and
// nothing to lapse: a person whose role carries admin.access switches in, and a person whose role does
// not is never shown the way. An expired SESSION is a different event with a different answer, and it
// is handled where it belongs — AuthGate returns the whole app to the sign-in screen rather than
// popping a prompt over one surface.
// CRITICALITY: MEDIUM - it decides which surface renders. The gateway, not this reducer, decides what
// either surface may actually do.

export type Surface = "chat" | "admin";

export interface SurfaceState {
  surface: Surface;
}

export type SurfaceAction = { type: "requestAdmin"; isAdmin: boolean } | { type: "goChat" };

export const initialSurface: SurfaceState = { surface: "chat" };

export function reduceSurface(state: SurfaceState, action: SurfaceAction): SurfaceState {
  switch (action.type) {
    case "requestAdmin":
      // isAdmin is still checked although the badge is hidden without it. The keyboard shortcut is the
      // reason: it fires regardless of what is on screen, so a person whose role lacks admin.access
      // would otherwise land on a surface whose every call 403s. Refusing here keeps them on Chat, and
      // the gateway refuses independently — this is the courteous half, not the enforcing one.
      return action.isAdmin ? { surface: "admin" } : { surface: "chat" };
    case "goChat":
      return { surface: "chat" };
    default:
      return state;
  }
}
