// patronus-tui — the operator terminal.
//
// BUSINESS PURPOSE: one terminal surface carrying the live event console and the administration an operator
// needs while reading it — which sources feed the corpus, which corpus answers, what the deployment settings
// are, and the admin shell. `make SERVE` opens this beside the stack.
//
// IT ADMINISTERS THROUGH THE GATEWAY'S OWN API. Every pane renders what /api/v1/admin/* returned and every
// change POSTs back to it, so this and the web surface cannot disagree about what is switched on. There are
// no rules here about which sources are legal or which settings are locked; there is one validator and it
// lives in the gateway.
//
// THE PASSWORD IS PROMPTED, NOT TAKEN FROM THE ENVIRONMENT. A credential in the environment of every
// terminal ends up in shell history, in `ps`, and in any process that inherits it — for something that
// unlocks a real PTY shell that is not a trade worth making. It is read with echo off, used once to
// establish a session, and not retained. The IDENTIFIER (a username or an email) is not a
// credential, so it may come from -user or PATRONUS_TUI_USER, and is prompted when neither is set.
//
// IT ASKS FOR AN IDENTIFIER, NOT AN EMAIL. The gateway has accepted either since usernames landed
// (pkg/api/auth.go folds on "@"), and pkg/tui.Login has always named the field `identifier` — but this
// surface still said "email:", so the one account signed in by username looked unsupported from the
// terminal. The web surface says "Username or email"; so does this now.
//
// IT SIGNS IN; IT NO LONGER ESCALATES. ADR-0017 replaced passcode elevation with named accounts, so
// this asks for an account and password and the gateway decides from the account's role whether the
// admin panes are reachable. The operator passcode survives for exactly one thing: claiming a gateway
// that has no accounts yet.
//
// CRITICALITY: MED — it changes what the gateway ingests from; it cannot change what an existing answer cites.
// DEPENDENCIES: pkg/tui (model + admin client), pkg/obsctl (the console's own model), pkg/ttyraw (terminal).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"patronus/pkg/tui"
)

func main() { os.Exit(run()) }

func run() int {
	gateway := flag.String("gateway", envOr("PATRONUS_GATEWAY", "http://127.0.0.1:8000"), "gateway admin API (loopback only)")
	obsAddr := flag.String("obs", envOr("PATRONUS_OBS_ADDR", "127.0.0.1:8010"), "observability daemon address")
	backlog := flag.Int("backlog", 200, "events to load before going live")
	user := flag.String("user", envOr("PATRONUS_TUI_USER", ""), "username or email to sign in as (prompted when unset)")
	flag.Parse()

	client, err := tui.NewClient(*gateway)
	if err != nil {
		// The loopback refusal is the one error worth spelling out: it is a security property, not a typo.
		fmt.Fprintf(os.Stderr, "patronus-tui: %v\n", err)
		if errors.Is(err, tui.ErrNotLoopback) {
			fmt.Fprintln(os.Stderr,
				"  the admin API is reachable only on the gateway host, and your password must not leave it.")
		}
		return 2
	}
	if !ttyraw.IsTerminal() {
		fmt.Fprintln(os.Stderr, "patronus-tui: stdin is not a terminal")
		return 2
	}

	if code := signIn(client, *user); code != 0 {
		return code
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	model := tui.New(obsctl.New(5000))
	model.SetSize(ttyraw.Size()) // before the first draw, or the first frame is 80x24
	model.SetGateway(*gateway)
	restore, err := ttyraw.Enter()
	if err != nil {
		fmt.Fprintf(os.Stderr, "patronus-tui: %v\n", err)
		return 1
	}
	// Restoring the terminal is deferred FIRST so it runs last, after the alternate screen is left: an
	// operator whose shell comes back with no echo has a worse problem than whatever brought them here.
	defer restore()
	enterAltScreen()
	defer leaveAltScreen()

	return loop(ctx, model, client, *obsAddr, *backlog)
}

// signIn prompts for credentials and establishes the session.
//
// Each refusal gets its own sentence, because each needs a different thing done about it.
func signIn(client *tui.Client, userFlag string) int {
	identifier := strings.TrimSpace(userFlag)
	if identifier == "" {
		var err error
		if identifier, err = promptLine("username or email: "); err != nil {
			fmt.Fprintf(os.Stderr, "patronus-tui: could not read the account: %v\n", err)
			return 1
		}
	}
	if identifier == "" {
		fmt.Fprintln(os.Stderr, "patronus-tui: no username or email given")
		return 2
	}
	passcode, err := ttyraw.ReadSecret("password: ")
	if errors.Is(err, ttyraw.ErrAborted) {
		return 130 // the conventional code for an interrupted command; nothing to report
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "patronus-tui: could not read the passcode: %v\n", err)
		return 1
	}
	if strings.TrimSpace(passcode) == "" {
		fmt.Fprintln(os.Stderr, "patronus-tui: no password given")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch err := client.Login(ctx, identifier, passcode); {
	case err == nil:
		return 0
	case errors.Is(err, tui.ErrBadCredentials):
		fmt.Fprintln(os.Stderr, "patronus-tui: "+err.Error())
		fmt.Fprintln(os.Stderr, "  if this gateway has no accounts yet, claim it from the web surface first.")
		return 2
	case errors.Is(err, tui.ErrPasswordChangeRequired):
		// The identifier and the password were both RIGHT. Saying so matters: this used to surface as
		// "this session may not reach the admin surface" one pane later, which reads as the account
		// lacking the Admin role and sends you looking at permissions.
		fmt.Fprintln(os.Stderr, "patronus-tui: "+err.Error())
		fmt.Fprintln(os.Stderr, "  the sign-in itself was accepted — every account an administrator creates")
		fmt.Fprintln(os.Stderr, "  (or resets) starts with a temporary password. Set your own on the web")
		fmt.Fprintln(os.Stderr, "  surface, then sign in here with it.")
		return 2
	case errors.Is(err, tui.ErrUnreachable):
		fmt.Fprintln(os.Stderr, "patronus-tui: the gateway did not answer — is it running?")
		return 2
	default:
		fmt.Fprintf(os.Stderr, "patronus-tui: %v\n", err)
		return 1
	}
}

// promptLine reads one visible line from stdin, for a value that is not a secret.
//
// Plain canonical-mode reading, deliberately: ttyraw's ReadSecret turns echo off, and an account prompt
// that hides what you type is a usability defect rather than a security measure.
func promptLine(prompt string) (string, error) {
	fmt.Print(prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// loop is the event/key pump. Data for a pane is fetched when it is first shown and on demand with r, not
// on a timer: a pane that refreshes under the operator is one that moves the row they were about to toggle.
func loop(ctx context.Context, model *tui.Model, client *tui.Client, obsAddr string, backlog int) int {
	events := streamEvents(ctx, model.Console(), model.SetConsoleStream, obsAddr, backlog)
	input := readBytes(ctx)
	resize := watchResize(ctx)
	var decoder tui.Decoder

	loadPane(ctx, model, client)
	draw(model)

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-resize:
			model.SetSize(ttyraw.Size())
			draw(model)
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			model.Console().Add(event)
			if model.Pane() == tui.PaneConsole {
				draw(model)
			}
		case chunk, ok := <-input:
			if !ok {
				return 0
			}
			for _, key := range decoder.Feed(chunk) {
				previous := model.Pane()
				switch model.Apply(key) {
				case tui.Quit:
					return 0
				case tui.Toggle:
					toggleSelected(ctx, model, client)
				case tui.Reload:
					loadPane(ctx, model, client)
				case tui.OpenShell:
					// The shell owns the screen and stdin while attached; the TUI resumes on detach.
					runShell(ctx, model, client, input, &decoder, resize)
					loadPane(ctx, model, client)
				}
				if model.Pane() != previous {
					loadPane(ctx, model, client)
				}
			}
			draw(model)
		}
	}
}

// runShell attaches the admin PTY and pumps bytes until the operator detaches or the shell exits.
//
// IT TAKES OVER THE SCREEN AND STDIN. PTY output is raw terminal bytes, so it is written through untouched
// and the TUI draws nothing until it returns. Anything the decoder was still holding is flushed into the
// session first: those bytes were typed for the terminal, and dropping them because they arrived mid-escape
// would corrupt the session's first keystroke.
func runShell(ctx context.Context, model *tui.Model, client *tui.Client, input <-chan []byte, decoder *tui.Decoder, resize <-chan struct{}) {
	shellCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	session, err := client.AttachShell(shellCtx)
	if err != nil {
		model.SetError(err.Error())
		return
	}
	defer session.Close()

	cols, rows := ttyraw.Size()
	_ = session.Resize(cols, rows)

	fmt.Print(clearScreen)
	// The banner says what detaching DOES, not just which key: the session ends with the stream.
	fmt.Printf("\r\n[ admin shell on the gateway host · %s; the session cannot be resumed ]\r\n\r\n", tui.DetachHint)
	if pending := decoder.Pending(); len(pending) > 0 {
		_ = session.Write(pending)
	}

	output := make(chan []byte, 16)
	go func() {
		defer close(output)
		for {
			chunk, err := session.Read()
			if err != nil {
				return
			}
			select {
			case output <- chunk:
			case <-shellCtx.Done():
				return
			}
		}
	}()

	for {
		select {
		case <-shellCtx.Done():
			return
		case <-resize:
			model.SetSize(ttyraw.Size())
			cols, rows := ttyraw.Size()
			_ = session.Resize(cols, rows)
		case chunk, ok := <-output:
			if !ok {
				model.SetStatus("the shell exited")
				return
			}
			_, _ = os.Stdout.Write(chunk) // raw: the PTY is drawing, not us
		case chunk, ok := <-input:
			if !ok {
				return
			}
			// The detach key is intercepted here and never forwarded: it is the only way back, and a shell
			// that swallowed it would strand the operator in a session they could only leave by killing it.
			if index := bytes.IndexByte(chunk, tui.DetachKey); index >= 0 {
				if index > 0 {
					_ = session.Write(chunk[:index])
				}
				model.SetStatus("detached from the shell")
				return
			}
			if err := session.Write(chunk); err != nil {
				model.SetStatus("the shell session ended")
				return
			}
		}
	}
}

// toggleSelected flips the highlighted source at the gateway, then RE-READS rather than assuming.
//
// Optimistically flipping the local row would show an activation the gateway may have refused — and the
// gateway is the thing the web surface reads, so the two would disagree on screen.
func toggleSelected(ctx context.Context, model *tui.Model, client *tui.Client) {
	row, ok := model.Selected()
	if !ok {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := client.SetSource(callCtx, row.ID, !row.Active); err != nil {
		model.SetError(err.Error())
		return
	}
	verb := "activated"
	if row.Active {
		verb = "deactivated"
	}
	model.SetStatus(verb + " " + row.ID)
	loadPane(ctx, model, client)
}

// loadPane fetches whatever the visible pane shows. A failure is reported in the footer and leaves the
// previous rows in place: blanking the pane would claim the data is empty when it is merely unfetched.
func loadPane(ctx context.Context, model *tui.Model, client *tui.Client) {
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch model.Pane() {
	case tui.PaneHome:
		// Home SUMMARISES the other panes, so arriving there fetches what it summarises. Without this the
		// landing page greets an operator with "not read yet" on every line, which is a worse first
		// impression than the scrolling log it replaced. A failure on either leaves the other's summary
		// intact rather than blanking the page.
		var failures []string
		if rows, err := client.Sources(callCtx); err != nil {
			failures = append(failures, err.Error())
		} else {
			model.SetSources(rows)
		}
		if lines, err := client.Corpora(callCtx); err != nil {
			failures = append(failures, err.Error())
		} else {
			model.SetCorpora(lines)
		}
		if len(failures) > 0 {
			model.SetError(strings.Join(failures, "; "))
		}
	case tui.PaneSources:
		rows, err := client.Sources(callCtx)
		if err != nil {
			model.SetError(err.Error())
			return
		}
		model.SetSources(rows)
	case tui.PaneCorpora:
		lines, err := client.Corpora(callCtx)
		if err != nil {
			model.SetError(err.Error())
			return
		}
		model.SetCorpora(lines)
	case tui.PaneSettings:
		lines, err := client.Settings(callCtx)
		if err != nil {
			model.SetError(err.Error())
			return
		}
		model.SetSettings(lines)
	}
}

// --- terminal ------------------------------------------------------------------------------------------

const (
	altScreenOn  = "\x1b[?1049h\x1b[?25l"
	altScreenOff = "\x1b[?1049l\x1b[?25h"
	clearScreen  = "\x1b[H\x1b[2J"
	reset        = "\x1b[0m"
	// The bars are reverse video rather than a colour, so they read as chrome on every theme — including
	// the light ones, where a dim grey background disappears entirely.
	headerStyle = "\x1b[7m"
)

func enterAltScreen() { fmt.Print(altScreenOn) }
func leaveAltScreen() { fmt.Print(altScreenOff) }

func colour(level string) string {
	if os.Getenv("NO_COLOR") != "" {
		return "" // this writes to someone else's terminal; the convention is honoured
	}
	switch level {
	case "ERROR":
		return "\x1b[31m"
	case "WARN", "WARNING":
		return "\x1b[33m"
	case "INFO":
		return "\x1b[32m"
	}
	return ""
}

func draw(model *tui.Model) {
	body := model.BodyHeight()

	var sb strings.Builder
	sb.WriteString(clearScreen)
	sb.WriteString(headerStyle)
	sb.WriteString(model.Truncate(model.Header()))
	sb.WriteString(reset)
	sb.WriteString("\r\n")

	rows := model.PaneRows()
	if model.Pane() == tui.PaneConsole && rows == nil {
		rows = model.Console().Rows() // the console renders from its own model, at the size we just set
	}
	if len(rows) > body {
		// Keep the TAIL: a log is read from its newest end, and the admin panes are short enough that this
		// only ever bites on the console.
		rows = rows[len(rows)-body:]
	}
	for _, row := range rows {
		line := model.Truncate(row.Text)
		if c := colour(row.Level); c != "" {
			sb.WriteString(c + line + reset)
		} else {
			sb.WriteString(line)
		}
		sb.WriteString("\r\n")
	}
	// Pad to the bottom so the footer sits on the last line and the layout does not jump as content arrives.
	for i := len(rows); i < body; i++ {
		sb.WriteString("\r\n")
	}
	sb.WriteString(headerStyle)
	sb.WriteString(model.Truncate(model.Footer()))
	sb.WriteString(reset)
	fmt.Print(sb.String())
}

// readBytes is the ONE reader of stdin. Both modes consume from it: the panes through a tui.Decoder, the
// shell raw. Two readers would race for the same fd, and swapping between them would strand whatever the
// old one had already buffered — the first keystroke of a shell session is exactly where that shows up.
func readBytes(ctx context.Context) <-chan []byte {
	out := make(chan []byte, 16)
	go func() {
		defer close(out)
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case out <- chunk:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return out
}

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

// streamEvents subscribes to the observability daemon's NDJSON stream.
//
// THREE THINGS HERE WERE WRONG AND ARE WHY THE CONSOLE PANE SHOWED NOTHING:
//
//  1. The daemon serves HUMAN TEXT by default and NDJSON only for ?format=json. Without that parameter the
//     body is a rendered log, so the first decode failed on its first byte and no event ever arrived.
//  2. It is LINE-delimited, with an empty line as the idle heartbeat. A streaming json.Decoder treats that
//     heartbeat as a parse error and gives up; reading a line at a time and skipping what will not parse
//     costs one event instead of the whole stream.
//  3. Every failure returned SILENTLY. A console that is empty because the daemon is unreachable looked
//     exactly like a console that is empty because nothing has happened — so the pane reported nothing at
//     all, which is how this was found.
//
// The daemon being absent still costs only the console: the admin panes work without it, and the status
// says so rather than implying the TUI is broken.
func streamEvents(ctx context.Context, model *obsctl.Model, onState func(bool, string), addr string, backlog int) <-chan obs.Event {
	out := make(chan obs.Event, 256)
	go func() {
		defer close(out)
		fail := func(detail string) {
			onState(false, detail)
		}
		url := fmt.Sprintf("http://%s/stream?format=json&backlog=%d", addr, backlog)
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			fail("could not build the stream request: " + err.Error())
			return
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			fail("no event daemon at " + addr + " — start it with: make obsd")
			return
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			fail(fmt.Sprintf("the event daemon answered HTTP %d", response.StatusCode))
			return
		}
		onState(true, "")

		reader := bufio.NewReader(response.Body)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				fail("the event stream ended — press r to retry")
				return
			}
			if len(strings.TrimSpace(string(line))) == 0 {
				continue // the idle heartbeat
			}
			var event obs.Event
			if json.Unmarshal(line, &event) != nil {
				continue // a malformed line costs one event, not the stream
			}
			select {
			case out <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
