// Security-critical path matcher for the "no Admin over the network" boundary (used by vite.config.ts).
//
// BUSINESS PURPOSE: when the Vite server is bound outward for LAN chat testing (`make SERVE-LAN`), it proxies
// /api to the LOOPBACK gateway — which trusts 127.0.0.1 and would therefore serve the Admin routes (a real
// interactive PTY shell, RCE by design) to anything the proxy forwards. This decides which request targets are
// Admin routes so they can be denied at the Vite edge, BEFORE they can be proxied. It resolves the target the
// same way the gateway's router ultimately does, so a denylist can't be slipped with encoding/slash/traversal
// tricks: strip query/fragment, percent-DECODE, then RESOLVE path segments (drop "", drop ".", pop on "..")
// and lowercase. Segment resolution is the load-bearing step — without it "/api/v1/user/../admin/shell/stream"
// would miss a raw startsWith() yet still resolve to the admin route at the gateway.
// CRITICALITY: HIGH — this is the LAN boundary for an RCE-capable surface. Keep it strict; test every bypass.
// DEPENDENCIES: none (pure string logic); consumed by apps/web/vite.config.ts and adminPathGuard.test.ts.
//
// This file holds BOTH halves of the decision: which request targets are admin routes (below), and which
// request SOURCES may reach them (isLoopbackSource). The guard needs both, because denying on the target
// alone is what locked the operator out of their own machine — see isLoopbackSource's note.
export function isAdminPathOverNetwork(url: string): boolean {
  let raw = url.split(/[?#]/)[0];
  try {
    raw = decodeURIComponent(raw);
  } catch {
    // malformed %-encoding: the gateway would reject it too; match on the raw (still-encoded) path
  }
  // Resolve dot-segments and collapse slashes exactly like an RFC 3986 path resolver / Go's path.Clean, so
  // "/api/v1/x/../admin", "/api/v1/./admin" and "/api/v1//admin" all reduce to their real target. Lowercase
  // is belt-and-suspenders: our real routes are lowercase, so this can only over-match a non-existent
  // uppercase variant, never a legitimate chat/user/asset route.
  const out: string[] = [];
  for (const segment of raw.split("/")) {
    if (segment === "" || segment === ".") continue;
    if (segment === "..") {
      out.pop();
      continue;
    }
    out.push(segment);
  }
  const path = ("/" + out.join("/")).toLowerCase();
  return path === "/api/v1/admin" || path.startsWith("/api/v1/admin/");
}

// isLoopbackSource reports whether a connection came from this machine, given Node's socket.remoteAddress.
//
// WHY THIS EXISTS: the guard above used to be armed from the server's BIND HOST, once, at startup — so
// binding 0.0.0.0 to let a colleague reach chat denied admin to EVERY request, including the operator's own
// at 127.0.0.1. The boundary that was wanted is "admin must not be reachable from the network", and this is
// what states it precisely: deny by where the request came FROM, not by where the server could be reached.
//
// remoteAddress is the TCP peer from the kernel, not a client-supplied header, so it cannot be spoofed by a
// LAN caller. The STATED ASSUMPTION is that nothing else proxies into this server: a second reverse proxy on
// this host in front of Vite would make LAN traffic present as loopback, exactly as the Vite proxy does to
// the gateway. Vite is the outermost hop in both `make SERVE` and `make SERVE-LAN`, which is what makes that
// assumption hold there.
//
// An unknown source is NOT loopback — fail closed, as the gateway's own guard does.
export function isLoopbackSource(remoteAddress: string | undefined | null): boolean {
  if (!remoteAddress) {
    return false;
  }
  let host = remoteAddress.trim().toLowerCase();
  // "[::1]:54321" — a bracketed IPv6 literal with a port.
  if (host.startsWith("[")) {
    const close = host.indexOf("]");
    if (close === -1) {
      return false;
    }
    host = host.slice(1, close);
  }
  // IPv4-mapped IPv6 ("::ffff:127.0.0.1"), which is how a dual-stack listener reports an IPv4 peer. Only the
  // PREFIX form is unwrapped: matching it anywhere would read "dead::ffff:127.0.0.1" — not a loopback — as one.
  if (host.startsWith("::ffff:")) {
    host = host.slice("::ffff:".length);
  }
  if (host === "::1") {
    return true;
  }
  // The whole 127/8 block is loopback, not just 127.0.0.1.
  const octets = host.split(".");
  if (octets.length !== 4) {
    return false;
  }
  for (const octet of octets) {
    if (!/^\d{1,3}$/.test(octet) || Number(octet) > 255) {
      return false;
    }
  }
  return Number(octets[0]) === 127;
}
