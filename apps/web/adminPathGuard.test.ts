import { describe, expect, it } from "vitest";
import { isAdminPathOverNetwork, isLoopbackSource } from "./adminPathGuard";

// The LAN boundary for the Admin PTY shell. These cases mirror the adversarial probe matrix run against a live
// `make SERVE-LAN` topology; they keep the matcher strict if anyone later "simplifies" it back into a bypass.
describe("isAdminPathOverNetwork (LAN admin boundary)", () => {
  it("blocks admin routes — shell, cleaner, nav, exact prefix", () => {
    for (const u of [
      "/api/v1/admin",
      "/api/v1/admin/nav/launcher",
      "/api/v1/admin/nav/escalate",
      "/api/v1/admin/shell/stream",
      "/api/v1/admin/shell/input",
      "/api/v1/admin/shell/resize",
      "/api/v1/admin/cleaner/status",
      "/api/v1/admin/cleaner/reingest",
      "/api/v1/admin?x=1",
      "/api/v1/admin/#frag",
    ]) {
      expect(isAdminPathOverNetwork(u), u).toBe(true);
    }
  });

  it("blocks encoding/slash bypasses that would still resolve to admin at the gateway", () => {
    for (const u of [
      "/api/v1//admin/nav/launcher", // duplicate slash
      "/api/v1/%61dmin/nav/launcher", // percent-encoded 'a'
      "/api/v1/admin%2Fshell/stream", // encoded slash right after admin
      "/API/V1/ADMIN/nav", // uppercase
      "/api/v1/admin/../admin/shell", // traversal that still contains the prefix
      "/api/v1/admin/%ZZ", // malformed encoding under the admin prefix
    ]) {
      expect(isAdminPathOverNetwork(u), u).toBe(true);
    }
  });

  it("blocks dot-segment TRAVERSAL that resolves back down into admin (the push-review finding)", () => {
    for (const u of [
      "/api/v1/user/../admin/shell/stream", // the reported bypass: starts with /user, resolves to /admin
      "/api/v1/./admin", // single-dot segment
      "/api/v1/foo/../admin", // reduces to exactly /api/v1/admin
      "/api/v1/user/%2E%2E/admin/shell/stream", // encoded ".." after decode
      "/api/v1/user/../admin/../admin/shell", // multi-hop traversal ending in admin
    ]) {
      expect(isAdminPathOverNetwork(u), u).toBe(true);
    }
  });

  it("does NOT over-block traversal that resolves ABOVE /api/v1/admin (not an admin route)", () => {
    for (const u of [
      "/api/v1/%2E%2E/admin", // -> /api/admin (not /api/v1/admin), no such route
      "/api/v1/admin/../user/settings", // -> /api/v1/user/settings
      "/api/../healthz", // -> /healthz
    ]) {
      expect(isAdminPathOverNetwork(u), u).toBe(false);
    }
  });

  it("lets chat / user / assets / health through — never a false block", () => {
    for (const u of [
      "/healthz",
      "/api/chat",
      "/api/chat/sessions",
      "/api/entity",
      "/api/v1/user/settings",
      "/api/v1/user/cache/purge",
      "/api/v1/user/threads/bulk",
      "/api/document?ref=SN613",
      "/api/v1/administrator", // prefix-boundary: NOT an admin route
      "/api/v1/admins", // prefix-boundary: not "/admin" nor "/admin/"
    ]) {
      expect(isAdminPathOverNetwork(u), u).toBe(false);
    }
  });

  it("tolerates malformed percent-encoding on a non-admin path without throwing", () => {
    expect(() => isAdminPathOverNetwork("/api/chat/%ZZ")).not.toThrow();
    expect(isAdminPathOverNetwork("/api/chat/%ZZ")).toBe(false);
  });
});

// The other half of the LAN boundary: WHERE a request came from.
//
// This exists because the guard used to be armed from the server's bind host at startup, so `make SERVE`
// (bound outward so a colleague can reach chat) denied admin to the operator's own 127.0.0.1 requests too.
// These cases keep the rule per-source and keep it from being loosened into something a LAN peer satisfies.
describe("isLoopbackSource (who may reach the Admin surface)", () => {
  it("accepts this machine, in every shape Node reports it", () => {
    for (const addr of [
      "127.0.0.1",
      "::1",
      "[::1]",
      "[::1]:54321",          // bracketed IPv6 with a port
      "::ffff:127.0.0.1",     // IPv4-mapped: a dual-stack listener reporting an IPv4 peer
      "[::ffff:127.0.0.1]",
      "127.1.2.3",            // the whole 127/8 block is loopback
      "127.255.255.255",
      "  127.0.0.1  ",        // padded
      "::FFFF:127.0.0.1",     // uppercase hex
    ]) {
      expect(isLoopbackSource(addr), addr).toBe(true);
    }
  });

  it("refuses every non-loopback source, including the LAN shapes this guard exists for", () => {
    for (const addr of [
      "192.168.0.20",         // the measured LAN address of this host
      "192.168.1.1",
      "10.0.0.5",
      "172.16.0.9",
      "0.0.0.0",
      "::",
      "fe80::1",              // link-local, not loopback
      "2001:db8::1",
      "::ffff:192.168.0.20",  // a LAN peer via a dual-stack listener
      "[::ffff:10.0.0.5]:443",
      "128.0.0.1",            // one octet outside 127/8
      "126.255.255.255",
      "227.0.0.1",            // 127 must be the FIRST octet, not merely present
      "1.127.0.0",
      "dead::ffff:127.0.0.1", // ::ffff: only unwraps as a PREFIX — this is not loopback
      "0127.0.0.1",
      "127.0.0.256",          // out of range
      "127.0.0",              // too few octets
      "127.0.0.1.1",          // too many
      "127.0.0.x",
      "localhost",            // a NAME is not an address; remoteAddress never yields one
      // A bare IPv4 with a port is refused deliberately: socket.remoteAddress carries no port (that is
      // socket.remotePort), so accepting "host:port" would mean parsing a format the kernel never emits —
      // and inventing tolerance for formats the source cannot produce is how a parser grows a bypass. The
      // BRACKETED IPv6 form is accepted above because brackets delimit the address unambiguously.
      "127.0.0.1:54321",
      "[::1",                 // malformed bracket
      "",
      "   ",
    ]) {
      expect(isLoopbackSource(addr), addr).toBe(false);
    }
  });

  it("treats an unknown source as not loopback — fail closed, as the gateway's own guard does", () => {
    expect(isLoopbackSource(undefined)).toBe(false);
    expect(isLoopbackSource(null)).toBe(false);
  });
});
