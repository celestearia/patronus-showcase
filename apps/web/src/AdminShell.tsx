// AdminShell — the operator's interactive PTY terminal, rendered in the persistent Admin console panel.
//
// A real shell on the gateway host (like SSH), reachable only behind admin elevation. It stays mounted for
// the whole Admin session (the panel never unmounts it, even when collapsed), so the shell + scrollback
// PERSIST across section navigation. Transport mirrors the app's streaming: an EventSource carries PTY
// output (base64 chunks); keystrokes/resize go back as small POSTs. xterm.js renders it (screenReaderMode
// on) so full-screen programs behave and assistive tech can read the buffer.
//
// It exposes an imperative handle (ShellHandle): runCommand types a command into the live shell; writeNotice
// prints an app-authored status line (used so an AUDITED dashboard job can narrate itself into the terminal
// as a live view). It reports connection status upward so actions can disable when the shell isn't live. The
// whole effect is guarded on EventSource being present so headless/test renderers mount an inert host div.
import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from "react";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

// xterm's theme wants concrete colors; these track the Admin dark palette (bg / text / cyan-steel accent).
const TERM_THEME = {
  background: "#131620",
  foreground: "#c9ccd6",
  cursor: "#7bc4d4",
  cursorAccent: "#131620",
  selectionBackground: "#2b3550"
};

export type ShellStatus = "connecting" | "live" | "closed";

export interface ShellHandle {
  // runCommand types a command line into the live shell (as if the operator typed it + Enter).
  runCommand: (command: string) => void;
  // writeNotice prints an app-authored status line into the terminal (cyan), for an audited job to narrate.
  writeNotice: (text: string) => void;
  // writeLog prints a raw progress line (plain, e.g. streamed subprocess output) into the terminal.
  writeLog: (line: string) => void;
  focus: () => void;
}

interface AdminShellProps {
  onStatusChange?: (status: ShellStatus) => void;
}

function base64ToBytes(b64: string): Uint8Array {
  const binary = atob(b64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = "";
  for (let i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]);
  return btoa(binary);
}

const prefersReducedMotion = () =>
  typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

export const AdminShell = forwardRef<ShellHandle, AdminShellProps>(function AdminShell({ onStatusChange }, ref) {
  const hostRef = useRef<HTMLDivElement>(null);
  // The live API for this connection (run/writeNotice/focus); replaced each (re)connect, cleared on teardown.
  const apiRef = useRef<{
    run: (c: string) => void;
    writeNotice: (t: string) => void;
    writeLog: (l: string) => void;
    focus: () => void;
  } | null>(null);
  // Hold the latest onStatusChange without re-running the connection effect when the parent re-renders.
  const statusCbRef = useRef(onStatusChange);
  statusCbRef.current = onStatusChange;
  const [status, setStatus] = useState<ShellStatus>("connecting");
  // "unreachable" = the stream never went live (endpoint down / not deployed); "ended" = a live shell exited
  // or dropped. Distinguishing them keeps the overlay from mislabeling a never-connected console as "ended".
  const [closedReason, setClosedReason] = useState<"unreachable" | "ended">("unreachable");
  const [generation, setGeneration] = useState(0);

  const report = (next: ShellStatus) => {
    setStatus(next);
    statusCbRef.current?.(next);
  };

  useImperativeHandle(
    ref,
    () => ({
      runCommand: (command: string) => apiRef.current?.run(command),
      writeNotice: (text: string) => apiRef.current?.writeNotice(text),
      writeLog: (line: string) => apiRef.current?.writeLog(line),
      focus: () => apiRef.current?.focus()
    }),
    []
  );

  useEffect(() => {
    // Headless / test renderers have no EventSource — mount an inert host rather than crash on xterm.
    if (typeof EventSource === "undefined") return undefined;
    const host = hostRef.current;
    if (!host) return undefined;

    let disposed = false;
    let sessionId = "";
    report("connecting");

    const term = new Terminal({
      fontFamily: '"IBM Plex Mono", ui-monospace, Menlo, monospace',
      fontSize: 12.5,
      cursorBlink: !prefersReducedMotion(),
      screenReaderMode: true, // expose the buffer to assistive tech (the terminal is the surface's core capability)
      theme: TERM_THEME
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(host);
    const safeFit = () => {
      try {
        fit.fit();
      } catch {
        // A zero-size container (collapsed panel / initial layout) throws — ignore; ResizeObserver retries.
      }
    };
    safeFit();

    const postJSON = (path: string, payload: unknown) =>
      fetch(path, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload)
      }).catch(() => undefined);

    const sendInput = (data: string) => {
      if (sessionId) void postJSON("/api/v1/admin/shell/input", { id: sessionId, b64: bytesToBase64(new TextEncoder().encode(data)) });
    };
    const sendResize = () => {
      if (sessionId) void postJSON("/api/v1/admin/shell/resize", { id: sessionId, cols: term.cols, rows: term.rows });
    };

    let wentLive = false;
    const source = new EventSource("/api/v1/admin/shell/stream", { withCredentials: true });
    source.addEventListener("session", (event) => {
      sessionId = JSON.parse((event as MessageEvent).data).id;
      wentLive = true;
      if (!disposed) report("live");
      sendResize();
    });
    source.addEventListener("data", (event) => {
      term.write(base64ToBytes(JSON.parse((event as MessageEvent).data).b64));
    });
    source.addEventListener("exit", () => {
      term.write("\r\n\x1b[2m[session ended]\x1b[0m\r\n");
      source.close();
      if (!disposed) {
        setClosedReason("ended");
        report("closed");
      }
    });
    // EventSource auto-reconnects on error, but each reconnect spawns a NEW shell — close instead and let
    // the operator reconnect deliberately. A failure BEFORE the first "session" event means the endpoint is
    // unreachable (gateway down / not deployed), not a shell that ended.
    source.onerror = () => {
      source.close();
      if (!disposed) {
        setClosedReason(wentLive ? "ended" : "unreachable");
        report("closed");
      }
    };

    const onData = term.onData((data) => sendInput(data));
    const onResize = term.onResize(() => sendResize());
    const observer = new ResizeObserver(() => safeFit());
    observer.observe(host);
    term.focus();

    apiRef.current = {
      run: (command: string) => {
        sendInput(`${command}\r`);
        term.focus();
      },
      writeNotice: (text: string) => {
        // Cyan, on its own lines, so an audited job's narration reads as a system notice, not shell output.
        term.write(`\r\n\x1b[38;5;80m${text}\x1b[0m\r\n`);
      },
      writeLog: (line: string) => {
        // Raw progress line, plain colour — it IS the subprocess's own output, streamed live.
        term.write(`${line}\r\n`);
      },
      focus: () => term.focus()
    };

    return () => {
      disposed = true;
      apiRef.current = null;
      onData.dispose();
      onResize.dispose();
      observer.disconnect();
      source.close();
      term.dispose();
    };
  }, [generation]);

  return (
    <div className="admin-shell-wrap">
      <div className="admin-shell" ref={hostRef} />
      {status === "closed" ? (
        <div className="admin-shell-overlay" role="status">
          <span>
            {closedReason === "ended"
              ? "Session ended."
              : "Console unavailable — the gateway shell endpoint didn't respond."}
          </span>
          <button type="button" className="admin-action-btn" onClick={() => setGeneration((g) => g + 1)}>
            Reconnect
          </button>
        </div>
      ) : null}
    </div>
  );
});
