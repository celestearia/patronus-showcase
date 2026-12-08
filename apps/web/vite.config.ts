import { fileURLToPath } from "node:url";

import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { isAdminPathOverNetwork, isLoopbackSource } from "./adminPathGuard";
import { guideFsAllow } from "./guideFsAllow";

// Hard-block the Admin surface at the Vite edge for requests that come from the network.
//
// BUSINESS PURPOSE: `make SERVE` and `make SERVE-LAN` bind Vite outward (0.0.0.0) so a colleague can reach
// chat, while the Go gateway stays on loopback. The proxy below forwards /api to that loopback gateway, which
// means a proxied /api/v1/admin request arrives at the gateway as 127.0.0.1 and slips PAST its real-IP admin
// guard (admin_guard.go trusts loopback). The Admin surface is a real interactive PTY shell (RCE by design),
// so relying on the proxy-masked guard alone is unsafe — admin is denied here, before it can be proxied.
//
// THE RULE IS PER-REQUEST, BY SOURCE. It used to be decided once at startup from the BIND HOST: if the server
// was reachable from the LAN, admin was denied to everyone — so `make SERVE` (which binds outward for chat)
// locked the OPERATOR out of admin at 127.0.0.1 too, and the modal reported it as a missing passcode. Both
// halves are now explicit and unit-tested: isAdminPathOverNetwork for the target, isLoopbackSource for the
// source. A LAN peer is still refused; the operator on this host is not.
//
// KNOWN LIMITATION, stated rather than implied: the gateway's PATRONUS_ADMIN_TRUSTED_CIDRS escape hatch does
// NOT work through this proxy — a trusted non-loopback peer is refused here before the gateway ever sees it.
// Reach the gateway directly to use that hatch. Reimplementing CIDR matching at this edge would put a second
// copy of a security rule in a second language, which is worse than the gap.
// CRITICALITY: HIGH — this is the boundary that keeps the shell off the LAN during chat testing.
function blockAdminOverNetwork() {
  // isAdminPathOverNetwork (see ./adminPathGuard.ts, unit-tested) normalizes the request target the way the
  // gateway's mux ultimately resolves it, so this denylist can't be slipped with encoding/slash tricks. Every
  // other route — /api/chat, /api/entity, /api/v1/user/*, /api/document, figure assets, /healthz — falls
  // through to the proxy untouched, from any source.
  const denyAdmin = (req: { url?: string; socket?: { remoteAddress?: string } }, res: any, next: () => void) => {
    if (isAdminPathOverNetwork(req.url ?? "") && !isLoopbackSource(req.socket?.remoteAddress)) {
      res.statusCode = 403;
      res.setHeader("content-type", "text/plain; charset=utf-8");
      // The wording is load-bearing: the client distinguishes this from "no passcode configured" by it.
      res.end("Admin is not available over the network. Use the Admin surface on the gateway host.");
      return; // stop here — never fall through to the proxy
    }
    next();
  };
  return {
    name: "patronus-block-admin-over-network",
    // Both servers get the same rule. Preview is the LAN-tester build and dev may or may not be bound
    // outward; in either case what matters is where the request came from, not which server answered it.
    configurePreviewServer(server: any) {
      server.middlewares.use(denyAdmin);
    },
    configureServer(server: any) {
      server.middlewares.use(denyAdmin);
    },
  };
}

export default defineConfig({
  plugins: [react(), blockAdminOverNetwork()],
  // Force a single React/React-DOM instance. @lexical/react (the WYSIWYG composer) declares react as a peer, and
  // this tree has a stray second copy under node_modules/.pnpm; without deduping, Lexical's hooks can bind to a
  // different React than the app and throw "Invalid hook call / more than one copy of React". Dedupe pins both.
  resolve: {
    dedupe: ["react", "react-dom"]
  },
  server: {
    port: 5173,
    strictPort: false,
    // Test-only allowance for reading the committed UserGuide page; see guideFsAllow.ts for why it must
    // never apply to a served dev server.
    fs: guideFsAllow(Boolean(process.env.VITEST), fileURLToPath(new URL("../..", import.meta.url))),
    proxy: {
      "/api": "http://127.0.0.1:8000",
      "/healthz": "http://127.0.0.1:8000"
    }
  },
  // `vite preview` serves the production build (minified, no HMR/StrictMode double-render); it needs the
  // same loopback→gateway proxy the dev server has, or the SPA's /api calls 404. Used to serve a low-CPU
  // build to LAN testers (the gateway itself stays on loopback; only preview binds outward).
  preview: {
    port: 5173,
    strictPort: false,
    proxy: {
      "/api": "http://127.0.0.1:8000",
      "/healthz": "http://127.0.0.1:8000"
    }
  },
  test: {
    environment: "jsdom",
    setupFiles: "./src/test/setup.ts",
    globals: true
  }
});
