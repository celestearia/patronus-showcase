import { describe, expect, it } from "vitest";

import { initialSurface, reduceSurface } from "./surfaces";

// This suite shrank with the reducer it covers. It used to assert the passcode modal's lifecycle --
// that an unelevated request opened it, that cancelling always landed on Chat, that an expiry kept the
// Admin surface mounted behind the prompt. None of those states exist: ADR-0017 made admin access a
// property of the signed-in account, so there is nothing to acquire and nothing to lapse.
//
// What is left is worth keeping precisely because it is small: the reducer still decides whether a
// keyboard shortcut can put somebody on a surface their role cannot use.
describe("reduceSurface", () => {
  it("starts on chat", () => {
    expect(initialSurface).toEqual({ surface: "chat" });
  });

  it("switches to admin for a user whose role carries admin access", () => {
    expect(reduceSurface(initialSurface, { type: "requestAdmin", isAdmin: true })).toEqual({
      surface: "admin"
    });
  });

  // The badge is hidden without the role, so this is reachable only by the keyboard shortcut -- which
  // fires regardless of what is on screen. Landing somebody on a surface whose every call 403s would be
  // a dead end, so the reducer keeps them where they are.
  it("keeps a user whose role lacks admin access on chat", () => {
    expect(reduceSurface(initialSurface, { type: "requestAdmin", isAdmin: false })).toEqual({
      surface: "chat"
    });
  });

  it("returns to chat", () => {
    expect(reduceSurface({ surface: "admin" }, { type: "goChat" })).toEqual({ surface: "chat" });
  });

  // Identity assertions: a no-op action must not produce a new object, or every consumer re-renders on
  // every dispatch.
  it("is a no-op when already where the action would send it", () => {
    const onChat = { surface: "chat" } as const;
    expect(reduceSurface(onChat, { type: "goChat" })).toEqual(onChat);
    const onAdmin = { surface: "admin" } as const;
    expect(reduceSurface(onAdmin, { type: "requestAdmin", isAdmin: true })).toEqual(onAdmin);
  });

  it("ignores an unknown action rather than clearing the surface", () => {
    const onAdmin = { surface: "admin" } as const;
    // @ts-expect-error -- deliberately outside the union: a future action added to the type but not the
    // switch must leave the surface alone rather than fall through to a default that resets it.
    expect(reduceSurface(onAdmin, { type: "somethingNew" })).toBe(onAdmin);
  });
});
