// Who may read files above Vite's root.
//
// BUSINESS PURPOSE: Vite's root is apps/web, so UserGuide/index.html — one level above it — is denied by
// default. src/userGuideParity.test.ts has to read the COMMITTED page, because reading a freshly generated
// copy would prove nothing: the point is catching a page that fell behind its source.
//
// CRITICALITY: HIGH. `make SERVE` binds the DEV SERVER outward on the LAN so a colleague can test chat.
// Vite's fs.allow is what stops that server handing out arbitrary files from the repo, so widening it
// unconditionally to make a test pass would be a real hole. Tests serve nothing, so the allowance is
// granted to them and to nothing else. Kept here, free of Node types, so it can be unit-tested — vite.config.ts
// itself is outside the tsconfig include and does the path math.
export function guideFsAllow(isVitest: boolean, repoRoot: string): { allow: string[] } | undefined {
  return isVitest ? { allow: [repoRoot] } : undefined;
}
