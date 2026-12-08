// The operator TUI's model: which pane is showing, and what the keys do in it.
//
// BUSINESS PURPOSE: the terminal is where this tool is actually operated, and until now it held one view —
// the live event console. This is the shell that carries the console alongside the surfaces an operator
// needs while reading it: which sources are switched on, which corpus answers, what the deployment settings
// are. Activating a source here is the same change the web admin makes, because both call one endpoint.
//
// IT MUST NOT BECOME A SECOND IMPLEMENTATION. Every pane renders what the gateway's admin API returns and
// every action POSTs to it. The TUI holds no rules of its own about which sources are legal, which settings
// are locked or which corpus serves — if it did, the two surfaces would drift and an operator would have to
// learn which one to believe. This file therefore has NO HTTP and NO terminal I/O: it is a pure model over
// data someone else fetched, which is what makes the key handling testable without either.
//
// CRITICALITY: MED — a wrong frame misleads an operator; a wrong POST changes what the gateway ingests from.
// DEPENDENCIES: pkg/obsctl for the console pane's own model (delegated to, not reimplemented).
package tui

import (
	"fmt"
	"strings"
	"sync"

	"patronus/pkg/obsctl"
)

// Pane is one view in the shell.
type Pane int

const (
	// PaneHome is the landing pane: what this gateway is and whether it is healthy, at a glance. It exists
	// because the TUI used to open on the live event console — a scrolling log is a poor first thing to meet,
	// since it tells you what is happening without telling you what you are looking at.
	PaneHome Pane = iota
	// PaneConsole is the live event console — the existing obsctl model, delegated to in full.
	PaneConsole
	// PaneSources lists content sources and switches them on or off.
	PaneSources
	// PaneCorpora shows which corpus answers and whether it can be read.
	PaneCorpora
	// PaneSettings shows the instance settings and the deployment floors.
	PaneSettings
	// PaneShell is the admin PTY. It is listed LAST and deliberately: it is the one pane that is a remote
	// shell, and an operator should have to go looking for it rather than land on it.
	PaneShell
)

// panes is the display order, which is also the number order an operator types.
var panes = []Pane{PaneHome, PaneConsole, PaneSources, PaneCorpora, PaneSettings, PaneShell}

// Title is the pane's label in the tab bar.
func (p Pane) Title() string {
	switch p {
	case PaneHome:
		return "home"
	case PaneConsole:
		return "console"
	case PaneSources:
		return "sources"
	case PaneCorpora:
		return "corpora"
	case PaneSettings:
		return "settings"
	case PaneShell:
		return "shell"
	}
	return "?"
}

// SourceRow is one provider as the sources pane renders it. It mirrors the admin API's SourceView rather
// than redefining it: the TUI's job is to show what the gateway said, not to decide it.
type SourceRow struct {
	ID          string
	Label       string
	Kind        string
	Active      bool
	Implemented bool
	BaseURL     string
	Reason      string // why it cannot be activated; empty when it can
	SelfHosted  bool
}

// Action is what the caller must do after a keypress. The model never performs I/O itself.
type Action int

const (
	// Redraw means the frame changed and nothing else is required.
	Redraw Action = iota
	// Quit means the operator asked to leave.
	Quit
	// Refilter means the console's event subscription must be reopened with new filters.
	Refilter
	// Toggle means the highlighted source should be activated or deactivated at the gateway.
	Toggle
	// Reload means the current pane's data should be fetched again.
	Reload
	// OpenShell means the operator asked for the admin PTY.
	OpenShell
)

// Model is the whole TUI state.
type Model struct {
	pane    Pane
	console *obsctl.Model

	sources  []SourceRow
	corpora  []CorpusLine
	settings []SettingLine
	cursor   int

	// status is a one-line result of the last action, shown in the footer. Cleared on the next keypress so
	// a stale "activated" cannot sit under a later failure.
	status string
	// err holds the last failure, kept separate from status so a failure is never rendered as a success.
	err string

	// The stream runs on its own goroutine, so its state is guarded. Everything else here is touched only
	// from the key/draw loop.
	mu           sync.Mutex
	streamUp     bool
	streamDetail string

	width, height int
	gateway       string
}

// New builds the shell around an existing console model, so the console pane behaves exactly as `make obs`
// does rather than being a second, slightly different viewer. It opens on the HOME pane: an operator
// arriving at a terminal should be told what they are looking at before being shown a scrolling log.
//
// A NIL CONSOLE IS TOLERATED rather than fatal: the admin panes are useful on their own, and a TUI that
// panics the first time someone presses a key is a worse failure than one that says the console is absent.
// Every console access below is guarded for the same reason — the panes that do not need it keep working.
func New(console *obsctl.Model) *Model {
	m := &Model{pane: PaneHome, console: console}
	m.SetSize(80, 24) // replaced by the real size as soon as the caller measures the terminal
	return m
}

// hasConsole reports whether the console pane can render or take keys.
func (m *Model) hasConsole() bool { return m.console != nil }

// SetConsoleStream records whether the event stream is actually connected, and why not when it is not.
//
// SEPARATE FROM hasConsole ON PURPOSE. Home used to report "console attached" whenever a console MODEL
// existed, which is true even with no daemon anywhere — a pty run against a deliberately absent daemon still
// said attached. That is the same class of lie as a green pip that cannot go red: it answers the question
// the operator asked with a fact about something else.
//
// Safe to call from the stream goroutine; the caller redraws on the next event or keypress.
func (m *Model) SetConsoleStream(connected bool, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamUp, m.streamDetail = connected, detail
}

// consoleStream reports the stream state under the lock.
func (m *Model) consoleStream() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamUp, m.streamDetail
}

// SetSize records the terminal size and FORWARDS IT TO THE CONSOLE MODEL.
//
// The forwarding is the whole point. obsctl.Model defaults to 80x24 and renders its own rows against those
// numbers, so a TUI that never set them cropped every event line at 80 columns and drew 22 rows of log into
// an 88-row window — reported, accurately, as "ugly and cropped". The standalone console sets this on start
// and on every SIGWINCH; the shell has to do the same or it is a worse viewer than the one it replaced.
func (m *Model) SetSize(width, height int) {
	m.width, m.height = max(1, width), max(1, height)
	if m.console != nil {
		m.console.Width = m.width
		// The console computes its OWN BodyHeight by subtracting the header and footer IT would draw — but
		// the shell draws those, not the console, and only renders its Rows(). So it is handed the body it
		// should fill PLUS that chrome, which makes its BodyHeight come out exactly equal to the shell's
		// body. Handing it the raw body instead left two or three blank rows at the bottom of every frame.
		m.console.Height = m.BodyHeight() + consoleOwnChrome
	}
}

// shellChrome is the rows the shell itself occupies: one header bar, one footer bar.
const shellChrome = 2

// consoleOwnChrome is the header and footer obsctl.Model subtracts in its own BodyHeight. The shell draws
// neither, so it is added back when handing the console a height — see SetSize.
const consoleOwnChrome = 2

// Width and Height report the terminal size the model was last given.
func (m *Model) Width() int  { return m.width }
func (m *Model) Height() int { return m.height }

// BodyHeight is the rows available to a pane, after the shell's own chrome.
func (m *Model) BodyHeight() int { return max(1, m.height-shellChrome) }

// Pane reports the visible pane.
func (m *Model) Pane() Pane { return m.pane }

// Console exposes the delegated console model, so the renderer can draw it unchanged.
func (m *Model) Console() *obsctl.Model { return m.console }

// SetSources replaces the sources listing, keeping the cursor on a valid row.
//
// The cursor is CLAMPED rather than reset: a refresh that arrives while an operator is part-way down the
// list must not jump them back to the top, which is how you toggle the wrong row.
func (m *Model) SetSources(rows []SourceRow) {
	m.sources = rows
	if m.cursor >= len(rows) {
		m.cursor = max(0, len(rows)-1)
	}
}

// Sources returns the current listing.
func (m *Model) Sources() []SourceRow { return m.sources }

// Cursor reports the highlighted row index.
func (m *Model) Cursor() int { return m.cursor }

// Selected returns the highlighted source, if there is one.
func (m *Model) Selected() (SourceRow, bool) {
	if m.pane != PaneSources || m.cursor < 0 || m.cursor >= len(m.sources) {
		return SourceRow{}, false
	}
	return m.sources[m.cursor], true
}

// SetStatus records the outcome of an action for the footer.
func (m *Model) SetStatus(text string) { m.status, m.err = text, "" }

// SetError records a failure. Kept distinct from status so a refusal is never shown as a success.
func (m *Model) SetError(text string) { m.err, m.status = text, "" }

// Status returns the footer message and whether it is a failure.
func (m *Model) Status() (string, bool) {
	if m.err != "" {
		return m.err, true
	}
	return m.status, false
}

// Apply handles one keypress and says what the caller must do.
//
// PANE SWITCHING IS HANDLED FIRST, before the active pane sees the key. Without that, the console's own "q"
// would quit the whole TUI from inside any pane, and its filter keys would swallow the digits that switch
// panes — an operator would be stuck in whichever view they opened.
func (m *Model) Apply(key obsctl.Key) Action {
	// Any keypress clears a stale result, so the footer always describes the CURRENT action.
	m.status, m.err = "", ""

	switch key {
	case "1", "2", "3", "4", "5", "6":
		index := int(key[0] - '1')
		if index < len(panes) {
			m.pane = panes[index]
		}
		return Redraw
	case "tab":
		m.pane = panes[(m.paneIndex()+1)%len(panes)]
		return Redraw
	case "ctrl-c":
		return Quit
	}

	if m.pane == PaneConsole {
		if !m.hasConsole() {
			// No console attached: only the keys the shell itself owns can work here.
			if key == "q" {
				return Quit
			}
			return Redraw
		}
		// The console owns its keys entirely — filters, pause, scroll — so it keeps behaving as it does
		// standalone. Its Quit becomes ours.
		switch m.console.Apply(key) {
		case obsctl.Quit:
			return Quit
		case obsctl.Refilter:
			return Refilter
		default:
			return Redraw
		}
	}

	switch key {
	case "q":
		return Quit
	case "r":
		return Reload
	}

	if m.pane == PaneShell && key == "enter" {
		return OpenShell
	}

	if m.pane != PaneSources {
		return Redraw
	}
	switch key {
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
		return Redraw
	case "down", "j":
		m.cursor = min(len(m.sources)-1, m.cursor+1)
		if m.cursor < 0 {
			m.cursor = 0
		}
		return Redraw
	case " ", "enter":
		row, ok := m.Selected()
		if !ok {
			return Redraw
		}
		// REFUSED HERE AS WELL AS AT THE GATEWAY, and that is deliberate rather than duplicated logic: the
		// gateway's refusal is authoritative and still runs, but telling the operator immediately — with the
		// reason the gateway already supplied in the listing — beats a round trip to be told no.
		if !row.Active && !row.Implemented {
			m.SetError(row.Reason)
			return Redraw
		}
		if !row.Active && row.SelfHosted && strings.TrimSpace(row.BaseURL) == "" {
			m.SetError(fmt.Sprintf("%s is self-hosted — set its instance URL from the web admin first.", row.Label))
			return Redraw
		}
		return Toggle
	}
	return Redraw
}

func (m *Model) paneIndex() int {
	for i, pane := range panes {
		if pane == m.pane {
			return i
		}
	}
	return 0
}

// Header renders the title and tab bar as one full-width line.
//
// It is drawn in reverse video by the caller, so it must be padded to the terminal width or the bar stops
// mid-screen and the chrome looks broken rather than deliberate.
func (m *Model) Header() string {
	// Short on purpose: " PATRONUS · operator " plus six tabs came to 84 columns and lost the last tab on an
	// 80-column terminal — the narrowest anyone reasonably uses, and the one a tab bar must survive.
	left := " patronus "
	for i, pane := range panes {
		if pane == m.pane {
			// The active tab is bracketed rather than coloured: reverse video is already in use for the
			// bar, so a second colour here would fight it on terminals that render both.
			left += fmt.Sprintf("[%d %s]", i+1, pane.Title())
		} else {
			left += fmt.Sprintf(" %d %s ", i+1, pane.Title())
		}
	}
	// The right side names WHICH gateway is being administered. With more than one on a machine — a live one
	// and a probe, say — a tab bar that does not say which is a fast way to change the wrong thing.
	return padTo(left, m.gateway, m.width)
}

// SetGateway records the address shown in the header.
func (m *Model) SetGateway(addr string) {
	m.gateway = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(addr), "http://"), "https://")
	if m.gateway != "" {
		m.gateway = " " + m.gateway + " "
	}
}

// Footer renders the keys that work in the visible pane, with the last result right-aligned.
func (m *Model) Footer() string {
	var keys string
	switch m.pane {
	case PaneHome:
		keys = " 1-6 pane · tab next · r reload · q quit"
	case PaneConsole:
		keys = " e event · l level · r request · space pause · j/k scroll · q quit"
	case PaneSources:
		keys = " ↑↓ move · space toggle · r reload · tab pane · q quit"
	case PaneShell:
		keys = " enter open the admin shell · r reload · tab pane · q quit"
	default:
		keys = " r reload · tab pane · q quit"
	}
	right := ""
	if text, failed := m.Status(); text != "" {
		right = "ok · " + text
		if failed {
			right = "refused · " + text
		}
		right += " "
	}
	return padTo(keys, right, m.width)
}

// padTo lays left and right against the two edges of a line exactly width wide, truncating the LEFT when
// they will not both fit — the right side carries the status, which is the part worth keeping.
func padTo(left, right string, width int) string {
	if width <= 0 {
		return left
	}
	leftRunes, rightRunes := []rune(left), []rune(right)
	if len(rightRunes) >= width {
		return string(rightRunes[:width])
	}
	room := width - len(rightRunes)
	if len(leftRunes) > room {
		return string(leftRunes[:room]) + string(rightRunes)
	}
	return string(leftRunes) + strings.Repeat(" ", room-len(leftRunes)) + string(rightRunes)
}

// Truncate cuts a line to the terminal width, counting RUNES rather than bytes.
//
// Counting bytes would split a multi-byte character and emit a partial rune, which terminals render as a
// replacement glyph and which shifts every column after it. Corpus content and operator-typed labels both
// contain non-ASCII, so this is a real case rather than a theoretical one.
func (m *Model) Truncate(line string) string {
	runes := []rune(line)
	if m.width <= 0 || len(runes) <= m.width {
		return line
	}
	if m.width <= 1 {
		return string(runes[:m.width])
	}
	return string(runes[:m.width-1]) + "…"
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// --- pane rendering ------------------------------------------------------------------------------------
//
// Rows are built HERE, as data, rather than printed by the command. That keeps every pane's content
// assertable in a test without a terminal, and it means the command has exactly one draw path for all five
// panes — the console's rows come from obsctl.Model.Rows() and these come from PaneRows(), in the same shape.

// SetCorpora replaces the corpora listing.
func (m *Model) SetCorpora(lines []CorpusLine) { m.corpora = lines }

// SetSettings replaces the settings listing.
func (m *Model) SetSettings(lines []SettingLine) { m.settings = lines }

// PaneRows renders the visible NON-console pane. The console renders itself, from its own model.
func (m *Model) PaneRows() []obsctl.Row {
	switch m.pane {
	case PaneHome:
		return m.homeRows()
	case PaneSources:
		return m.sourceRows()
	case PaneCorpora:
		return m.corpusRows()
	case PaneSettings:
		return m.settingRows()
	case PaneShell:
		return shellRows()
	case PaneConsole:
		// The console renders from its own model. With none attached, this pane must still say something
		// rather than leave the caller to dereference nil.
		if !m.hasConsole() {
			return []obsctl.Row{{Text: "  no event console attached — the admin panes still work", Level: "WARN"}}
		}
		// A console with no stream must SAY so. An empty pane because the daemon is unreachable looks
		// identical to an empty pane because nothing has happened yet.
		if connected, detail := m.consoleStream(); !connected && len(m.console.Rows()) == 0 {
			if detail == "" {
				detail = "connecting to the event daemon…"
			}
			return []obsctl.Row{{Text: "  " + detail, Level: "WARN"}}
		}
	}
	return nil
}

// homeRows is the landing summary: what this gateway is grounded in, what feeds it, and whether the console
// is attached. It is built from the data the other panes already hold, so arriving here costs no extra
// request — and anything not yet loaded says so rather than rendering a confident zero.
func (m *Model) homeRows() []obsctl.Row {
	rows := []obsctl.Row{
		{Text: ""},
		{Text: "   PATRONUS — operator terminal"},
		{Text: "   " + strings.Repeat("─", min(60, max(10, m.width-6)))},
		{Text: ""},
	}

	// Corpus: the single most important fact, so it is first and it names the failure when there is one.
	switch {
	case len(m.corpora) == 0:
		rows = append(rows, field("corpus", "not read yet — press "+paneKey(PaneCorpora)+", or r to reload", "WARN"))
	default:
		primary, found := CorpusLine{}, false
		for _, corpus := range m.corpora {
			if corpus.Role == "primary" {
				primary, found = corpus, true
			}
		}
		switch {
		case !found:
			rows = append(rows, field("corpus", "NO PRIMARY — nothing would ground an answer", "ERROR"))
		case !primary.Available:
			rows = append(rows, field("corpus", "UNAVAILABLE — "+primary.Detail, "ERROR"))
		default:
			rows = append(rows, field("corpus", primary.Detail, "INFO"))
		}
	}

	// Sources: what the corpus is built from.
	if len(m.sources) == 0 {
		rows = append(rows, field("sources", "not read yet — press "+paneKey(PaneSources)+", or r to reload", "WARN"))
	} else {
		active := make([]string, 0, len(m.sources))
		unbuilt := 0
		for _, src := range m.sources {
			if src.Active {
				active = append(active, src.ID)
			}
			if !src.Implemented {
				unbuilt++
			}
		}
		value, level := "none active", "WARN"
		if len(active) > 0 {
			value, level = strings.Join(active, ", "), "INFO"
		}
		if unbuilt > 0 {
			value += fmt.Sprintf("   (%d more available once built)", unbuilt)
		}
		rows = append(rows, field("sources", value, level))
	}

	// Console: a daemon that is absent is normal and must not read as broken — but "streaming" must mean the
	// STREAM is connected, not merely that a console model was constructed.
	connected, detail := m.consoleStream()
	switch {
	case !m.hasConsole():
		rows = append(rows, field("console", "no event console — the admin panes still work", "WARN"))
	case connected:
		rows = append(rows, field("console", "streaming — press "+paneKey(PaneConsole), "INFO"))
	case detail != "":
		rows = append(rows, field("console", detail+" — the admin panes still work", "WARN"))
	default:
		rows = append(rows, field("console", "connecting…", "WARN"))
	}

	// The menu is DERIVED from the pane order, never typed out: hand-written numbers drift the moment a pane
	// is inserted, and a menu that sends an operator to the wrong key is worse than no menu. (It did: adding
	// home shifted every other pane by one and the hand-written list still said console was [1].)
	rows = append(rows, obsctl.Row{Text: ""}, obsctl.Row{Text: "   where to go"})
	for i, pane := range panes {
		if pane == PaneHome {
			continue
		}
		rows = append(rows, obsctl.Row{
			Text: fmt.Sprintf("     %d  %-9s %s", i+1, pane.Title(), pane.Blurb()),
		})
	}
	return rows
}

// field renders one aligned "label   value" line, so the home summary reads as a table rather than prose.
func field(label, value, level string) obsctl.Row {
	return obsctl.Row{Text: fmt.Sprintf("   %-9s %s", label, value), Level: level}
}

// Blurb is the one-line description of what a pane is for, used by the home menu.
func (p Pane) Blurb() string {
	switch p {
	case PaneHome:
		return "this summary"
	case PaneConsole:
		return "live events as answers are produced"
	case PaneSources:
		return "what the corpus is built from"
	case PaneCorpora:
		return "what answers are grounded in"
	case PaneSettings:
		return "what this deployment is configured with"
	case PaneShell:
		return "the admin PTY on this host"
	}
	return ""
}

func (m *Model) sourceRows() []obsctl.Row {
	if len(m.sources) == 0 {
		return []obsctl.Row{{Text: "   no sources reported — press r to reload", Level: "WARN"}}
	}
	rows := []obsctl.Row{
		{Text: ""},
		{Text: "   what the corpus is built FROM · space toggles the highlighted row"},
		{Text: ""},
		{Text: fmt.Sprintf("     %-7s %-12s %-9s %s", "state", "id", "kind", "source")},
		{Text: "   " + strings.Repeat("─", min(70, max(10, m.width-6)))},
	}
	for i, src := range m.sources {
		cursor := "   "
		if i == m.cursor {
			cursor = " > "
		}
		// The state column distinguishes three things that must never look alike: switched on, available but
		// off, and not buildable at all. A greyed-out row that does not say WHY is just a mystery.
		state, level := "off", ""
		switch {
		case src.Active:
			state, level = "ACTIVE", "INFO"
		case !src.Implemented:
			state, level = "n/a", "WARN"
		}
		line := fmt.Sprintf("%s %-7s %-12s %-9s %s", cursor, state, src.ID, src.Kind, src.Label)
		if src.BaseURL != "" {
			line += "  " + src.BaseURL
		}
		rows = append(rows, obsctl.Row{Text: line, Level: level})
		if !src.Implemented && src.Reason != "" {
			rows = append(rows, obsctl.Row{Text: "             " + src.Reason, Level: "WARN"})
		}
	}
	return rows
}

func (m *Model) corpusRows() []obsctl.Row {
	if len(m.corpora) == 0 {
		return []obsctl.Row{{Text: "   no corpora reported — press r to reload", Level: "WARN"}}
	}
	rows := []obsctl.Row{
		{Text: ""},
		{Text: "   what every answer is grounded in"},
		{Text: ""},
		{Text: fmt.Sprintf("     %-6s %-14s %-11s %-6s %s", "state", "id", "role", "kind", "detail")},
		{Text: "   " + strings.Repeat("─", min(78, max(10, m.width-6)))},
	}
	for _, corpus := range m.corpora {
		state, level := "ok", ""
		if !corpus.Available {
			state, level = "DOWN", "ERROR"
		}
		rows = append(rows, obsctl.Row{
			Text:  fmt.Sprintf("     %-6s %-14s %-11s %-6s %s", state, corpus.ID, corpus.Role, corpus.Kind, corpus.Detail),
			Level: level,
		})
	}
	return rows
}

func (m *Model) settingRows() []obsctl.Row {
	if len(m.settings) == 0 {
		return []obsctl.Row{{Text: "   no settings reported — press r to reload", Level: "WARN"}}
	}
	// Stated rather than implied: this pane reads. Editing a setting from a terminal that cannot show the
	// validation rules would be a worse version of the web surface, not a faster one.
	rows := []obsctl.Row{
		{Text: ""},
		{Text: "   read-only here — change these on the web admin, which shows each rule"},
		{Text: ""},
		{Text: fmt.Sprintf("     %-8s %-28s %-11s %s", "", "key", "source", "value")},
		{Text: "   " + strings.Repeat("─", min(78, max(10, m.width-6)))},
	}
	for _, setting := range m.settings {
		marker := ""
		if setting.Locked {
			marker = "locked"
		}
		rows = append(rows, obsctl.Row{
			Text: fmt.Sprintf("     %-8s %-28s %-11s %s", marker, setting.Key, setting.Source, setting.Value),
		})
	}
	return rows
}

func shellRows() []obsctl.Row {
	return []obsctl.Row{
		{Text: "  the admin shell is a real PTY on the gateway host — RCE by design.", Level: "WARN"},
		{Text: ""},
		{Text: "  press enter to attach.  " + DetachHint + " — the session ends and cannot be resumed."},
		{Text: "  the shell is killed on detach; anything it launched keeps running.", Level: "WARN"},
		{Text: ""},
		{Text: "  it is the last pane on purpose: nothing should land here by tabbing."},
		{Text: "  every attach and detach is audited by the gateway."},
	}
}

// paneKey returns the digit that switches to a pane, so prose never hardcodes one.
func paneKey(want Pane) string {
	for i, pane := range panes {
		if pane == want {
			return fmt.Sprintf("%d", i+1)
		}
	}
	return "?"
}
