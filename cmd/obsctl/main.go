// patronus-obsctl — the live event console.
//
// BUSINESS PURPOSE: watch a running gateway from a terminal. It connects to the observability daemon,
// redraws as events arrive, and keeps the operator's intent (filters, pause, a pinned request) so that
// looking again is a keypress rather than a retyped command.
//
// CRITICALITY: LOW. A read-only viewer. It cannot affect an answer, and if it dies the gateway and the
// daemon do not notice.
//
// DEPENDENCIES: pkg/obsctl for state and rendering, pkg/obs for the Event contract, pkg/ttyraw for
// termios and the window size. No TUI library: raw mode plus a handful of ANSI sequences is the whole
// requirement, and this project has kept its dependency surface deliberately small.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"patronus/pkg/obs"
	"patronus/pkg/obsctl"
	"patronus/pkg/ttyraw"
)

func main() {
	addr := flag.String("addr", envOr("PATRONUS_OBS_ADDR", "127.0.0.1:8010"), "observability daemon address")
	backlog := flag.Int("backlog", 200, "events to load before going live")
	flag.Parse()

	if !isTerminal() {
		fmt.Fprintln(os.Stderr, "obsctl needs a terminal. For piping, use: curl -sN http://"+*addr+"/stream")
		os.Exit(1)
	}

	restore, err := enterRawMode()
	if err != nil {
		fmt.Fprintf(os.Stderr, "obsctl: cannot put the terminal in raw mode: %v\n", err)
		os.Exit(1)
	}
	// Restoring the terminal is not optional: leaving it in raw mode with the alternate screen active
	// hands the operator an unusable shell. Registered before anything can fail below.
	defer restore()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	enterAltScreen()
	defer leaveAltScreen()

	run(ctx, *addr, *backlog)
}

func run(ctx context.Context, addr string, backlog int) {
	model := obsctl.New(5000)
	model.Width, model.Height = terminalSize()

	keys := readKeys(ctx)
	resize := watchResize(ctx)

	// events is replaced whenever the filter changes, so a new subscription starts with the right query
	// rather than filtering a firehose locally forever.
	events, ready, cancelStream := stream(ctx, addr, model, backlog)
	defer func() { cancelStream() }()

	// A redraw tick bounds how often the screen is rewritten. Without it a burst of events would redraw
	// per event and the terminal would spend its time scrolling rather than showing.
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	dirty := true
	for {
		select {
		case <-ctx.Done():
			return

		case key := <-keys:
			switch model.Apply(key) {
			case obsctl.Quit:
				return
			case obsctl.Refilter:
				cancelStream()
				// Drop the old backlog: the new subscription replays its own, and keeping both showed
				// every event twice.
				model.ResetForRefilter()
				events, ready, cancelStream = stream(ctx, addr, model, backlog)
			}
			dirty = true

		case event, ok := <-events:
			if !ok {
				// The daemon went away. Keep the screen, say so, and retry — a console that exits when
				// the thing it watches restarts is a console you stop trusting.
				model.Connected = false
				model.Status = "daemon unreachable — retrying"
				dirty = true
				time.Sleep(time.Second)
				cancelStream()
				events, ready, cancelStream = stream(ctx, addr, model, backlog)
				continue
			}
			model.Connected, model.Status = true, ""
			model.Add(event)
			dirty = true

		case <-ready:
			// The SUBSCRIPTION is confirmed — a different fact from "an event arrived". Inferring the
			// connection from traffic meant an idle gateway was indistinguishable from a dead daemon:
			// the header read [disconnected] until somebody happened to ask Patronus a question, which
			// is precisely when an operator concludes the console is broken and stops using it.
			model.Connected, model.Status = true, ""
			// A closed channel is permanently ready and would spin this loop; nil blocks forever.
			ready = nil
			dirty = true

		case <-resize:
			model.Width, model.Height = terminalSize()
			dirty = true

		case <-ticker.C:
			if dirty {
				draw(model)
				dirty = false
			}
		}
	}
}

// stream opens an NDJSON subscription and returns a channel of events plus a cancel.
//
// JSON rather than the daemon's text rendering: this client does its own layout and colouring, and
// scraping a human-facing format to recover fields would be the same mistake the event boundary exists
// to avoid.
func stream(ctx context.Context, addr string, model *obsctl.Model, backlog int) (<-chan obs.Event, <-chan struct{}, func()) {
	streamCtx, cancel := context.WithCancel(ctx)
	out := make(chan obs.Event, 256)
	// Closed once the daemon has accepted the subscription, so the console can tell "connected and quiet"
	// from "not connected".
	ready := make(chan struct{})

	event, level, request := model.Filters()
	url := fmt.Sprintf("http://%s/stream?format=json&backlog=%d", addr, backlog)
	if event != "" {
		url += "&event=" + event
	}
	if level != "" {
		url += "&level=" + level
	}
	if request != "" {
		url += "&request=" + request
	}

	go func() {
		defer close(out)
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, url, nil)
		if err != nil {
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return
		}
		close(ready)
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			if len(strings.TrimSpace(string(line))) == 0 {
				continue // heartbeat
			}
			var decoded obs.Event
			if json.Unmarshal(line, &decoded) != nil {
				continue // a malformed line costs one event, not the stream
			}
			select {
			case out <- decoded:
			case <-streamCtx.Done():
				return
			}
		}
	}()
	return out, ready, cancel
}

// --- terminal ----------------------------------------------------------------------------------------
//
// The termios handling moved to pkg/ttyraw when the operator TUI needed the same thing. A second copy of a
// raw-mode entry whose restore path must be exactly right is how one of them ends up leaving the operator's
// shell with no echo and no Ctrl-C.

func isTerminal() bool { return ttyraw.IsTerminal() }

func enterRawMode() (func(), error) { return ttyraw.Enter() }

func terminalSize() (width, height int) { return ttyraw.Size() }

func watchResize(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	go func() {
		defer signal.Stop(sig)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

// readKeys decodes keypresses, including the escape sequences the arrow and page keys send.
func readKeys(ctx context.Context) <-chan obsctl.Key {
	out := make(chan obsctl.Key, 16)
	go func() {
		defer close(out)
		reader := bufio.NewReader(os.Stdin)
		for {
			if ctx.Err() != nil {
				return
			}
			b, err := reader.ReadByte()
			if err != nil {
				return
			}
			key := decode(b, reader)
			if key == "" {
				continue
			}
			select {
			case out <- key:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// decode turns one byte (plus any escape-sequence tail) into a Key.
func decode(b byte, reader *bufio.Reader) obsctl.Key {
	switch b {
	case 3: // ctrl-c — ISIG is off in raw mode, so this arrives as a byte rather than a signal
		return "ctrl-c"
	case 27: // ESC: either a bare escape or a CSI sequence
		if next, err := reader.ReadByte(); err == nil && next == '[' {
			return decodeCSI(reader)
		}
		return ""
	}
	return obsctl.Key(string(rune(b)))
}

func decodeCSI(reader *bufio.Reader) obsctl.Key {
	final, err := reader.ReadByte()
	if err != nil {
		return ""
	}
	switch final {
	case 'A':
		return "up"
	case 'B':
		return "down"
	case '5': // PgUp sends ESC [ 5 ~
		_, _ = reader.ReadByte()
		return "pgup"
	case '6': // PgDn sends ESC [ 6 ~
		_, _ = reader.ReadByte()
		return "pgdn"
	}
	return ""
}

// --- drawing -----------------------------------------------------------------------------------------

const (
	altScreenOn  = "\x1b[?1049h\x1b[?25l" // alternate buffer, cursor hidden
	altScreenOff = "\x1b[?1049l\x1b[?25h"
	clearScreen  = "\x1b[H\x1b[2J"
	reset        = "\x1b[0m"
)

func enterAltScreen() { fmt.Print(altScreenOn) }
func leaveAltScreen() { fmt.Print(altScreenOff) }

// colour returns the SGR prefix for a level, or "" when colour is disabled.
//
// NO_COLOR is honoured because this writes to someone else's terminal, and a console that ignores that
// convention is one an operator has to fight.
func colour(level string) string {
	if os.Getenv("NO_COLOR") != "" {
		return ""
	}
	switch level {
	case "ERROR":
		return "\x1b[31m" // red
	case "WARN", "WARNING":
		return "\x1b[33m" // yellow
	}
	return ""
}

func headerStyle() string {
	if os.Getenv("NO_COLOR") != "" {
		return ""
	}
	return "\x1b[7m" // reverse video, so the bars read as chrome rather than content
}

// draw paints one frame.
//
// Built as a single string and written ONCE. Painting incrementally makes a burst of events visibly tear;
// one write per frame is both simpler and steadier.
func draw(model *obsctl.Model) {
	var sb strings.Builder
	sb.WriteString(clearScreen)

	sb.WriteString(headerStyle())
	sb.WriteString(model.Header())
	sb.WriteString(reset)
	sb.WriteString("\r\n")

	rows := model.Rows()
	for _, row := range rows {
		if c := colour(row.Level); c != "" {
			sb.WriteString(c)
			sb.WriteString(row.Text)
			sb.WriteString(reset)
		} else {
			sb.WriteString(row.Text)
		}
		sb.WriteString("\r\n")
	}
	// Push the footer to the bottom so the layout does not jump as the list fills. BodyHeight already
	// accounts for the status line, so this stays exactly one screen.
	for i := len(rows); i < model.BodyHeight(); i++ {
		sb.WriteString("\r\n")
	}

	// The status gets its OWN line rather than replacing the footer. It used to take the footer's place,
	// which removed the key hints — including q:quit — at the one moment the operator is most likely to
	// be stuck and looking for them.
	if status := model.StatusLine(); status != "" {
		sb.WriteString(colour("WARN"))
		sb.WriteString(" " + status)
		sb.WriteString(reset)
		sb.WriteString("\r\n")
	}
	sb.WriteString(headerStyle())
	sb.WriteString(model.Footer())
	sb.WriteString(reset)
	fmt.Print(sb.String())
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
