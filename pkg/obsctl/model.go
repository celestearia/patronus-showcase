// Package obsctl is the terminal console's state and rendering, kept free of terminal I/O so it can be
// tested without a tty.
//
// BUSINESS PURPOSE: watching a gateway is a CONTINUOUS activity, not a series of questions. A command
// that prints and exits makes an operator retype their intent every time they want to look again; this
// holds the intent (filters, paused, selection) and redraws as events arrive.
//
// CRITICALITY: LOW. A read-only viewer; nothing here can affect an answer.
//
// DEPENDENCIES: pkg/obs for the Event contract. No terminal, no network — cmd/obsctl supplies both.
package obsctl

import (
	"fmt"
	"sort"
	"strings"

	"patronus/pkg/obs"
)

// Filter presets, cycled with one key rather than retyped.
var eventFilters = []struct {
	label string
	event string
}{
	{"all", ""},
	{"answers", "answer.complete"},
	{"requests", "http.request"},
	{"failures", "answer.failed"},
	{"subsystems", "subsystem.state"},
}

var levelFilters = []string{"", "INFO", "WARN", "ERROR"}

// Model is everything the console knows. Pure: Apply mutates it, Render turns it into a frame.
type Model struct {
	// events is a bounded backlog, oldest first. Bounded because a console left running overnight must
	// not grow without limit, and nothing above the visible scrollback is reachable anyway.
	events   []obs.Event
	capacity int

	Width, Height int
	Paused        bool
	Connected     bool
	// Status is a short line about the connection, shown when something is wrong.
	Status string

	eventIdx int // index into eventFilters
	levelIdx int // index into levelFilters
	request  string

	// offset is how far back from the newest event the viewport is scrolled. 0 means following live.
	offset int
	// seen counts events this console RECEIVED. Not events the gateway emitted: the daemon skips a
	// subscriber that falls behind, so under a burst this legitimately trails the daemon's own counter,
	// which /api/observability reports.
	seen int
}

// New returns a console model holding up to `capacity` events.
func New(capacity int) *Model {
	if capacity <= 0 {
		capacity = 2000
	}
	return &Model{capacity: capacity, Width: 80, Height: 24, Connected: false}
}

// Add records an event. Ignored while paused, so a paused console is genuinely frozen rather than
// silently scrolling underneath the operator.
func (m *Model) Add(event obs.Event) {
	if m.Paused {
		return
	}
	m.seen++
	m.events = append(m.events, event)
	if len(m.events) > m.capacity {
		m.events = m.events[len(m.events)-m.capacity:]
	}
}

// Filters returns the query the client should ask the daemon for. Filtering SERVER-side keeps the wire
// quiet and the model small; the same predicate is applied locally so a filter change is instant rather
// than waiting on a reconnect.
func (m *Model) Filters() (event, level, request string) {
	return eventFilters[m.eventIdx].event, levelFilters[m.levelIdx], m.request
}

// SetRequest pins the view to one request's story.
func (m *Model) SetRequest(id string) {
	m.request = id
	m.offset = 0
}

// visible returns the events passing the current filter, oldest first.
func (m *Model) visible() []obs.Event {
	event, level, request := m.Filters()
	out := make([]obs.Event, 0, len(m.events))
	for _, e := range m.events {
		if event != "" && e.Event != event {
			continue
		}
		if request != "" && e.Attrs["request_id"] != request {
			continue
		}
		if level != "" && severity(e.Level) < severity(level) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func severity(level string) int {
	switch strings.ToUpper(level) {
	case "DEBUG":
		return 0
	case "WARN", "WARNING":
		return 2
	case "ERROR":
		return 3
	default:
		return 1
	}
}

// ResetForRefilter clears the backlog ahead of a new subscription.
//
// The daemon replays a backlog on every /stream connect, so a filter change that kept the old events
// showed each one TWICE — seen live in a pty run as "4 shown / 20 seen" with every answer duplicated.
// The new subscription brings back exactly the events the new filter wants, so the old set is not just
// redundant, it is wrong.
func (m *Model) ResetForRefilter() {
	m.events, m.offset = nil, 0
}

// Key is a decoded keypress.
type Key string

// Outcome tells the caller what to do after a key.
type Outcome int

const (
	// Redraw means the frame changed.
	Redraw Outcome = iota
	// Quit means the operator asked to leave.
	Quit
	// Refilter means the daemon subscription should be reopened with new filters.
	Refilter
)

// Apply handles one keypress.
func (m *Model) Apply(key Key) Outcome {
	switch key {
	case "q", "ctrl-c":
		return Quit
	case " ":
		m.Paused = !m.Paused
		if !m.Paused {
			m.offset = 0 // resuming returns to following live
		}
		return Redraw
	case "e":
		m.eventIdx = (m.eventIdx + 1) % len(eventFilters)
		m.offset = 0
		return Refilter
	case "l":
		m.levelIdx = (m.levelIdx + 1) % len(levelFilters)
		m.offset = 0
		return Refilter
	case "r":
		// Pin to the newest visible event's request, or release if already pinned.
		if m.request != "" {
			m.request = ""
			return Refilter
		}
		if vis := m.visible(); len(vis) > 0 {
			if id := vis[len(vis)-1].Attrs["request_id"]; id != "" {
				m.request = id
				return Refilter
			}
		}
		return Redraw
	case "c":
		m.events, m.offset = nil, 0
		return Redraw
	case "up", "k":
		m.scroll(1)
		return Redraw
	case "down", "j":
		m.scroll(-1)
		return Redraw
	case "pgup":
		m.scroll(m.BodyHeight())
		return Redraw
	case "pgdn":
		m.scroll(-m.BodyHeight())
		return Redraw
	case "g":
		m.offset = max(0, len(m.visible())-m.BodyHeight())
		return Redraw
	case "G":
		m.offset = 0
		return Redraw
	}
	return Redraw
}

// scroll moves the viewport, clamped. Scrolling back implies pausing: an operator reading history does
// not want the ground moving under them.
func (m *Model) scroll(lines int) {
	maxOffset := max(0, len(m.visible())-m.BodyHeight())
	m.offset = min(maxOffset, max(0, m.offset+lines))
	if m.offset > 0 {
		m.Paused = true
	}
}

// BodyHeight is the rows available for events: everything except the header, the footer, and the status
// line when one is showing. Exported because the renderer pads to exactly this many rows, and computing
// it in two places is how the footer ends up one line off the bottom.
func (m *Model) BodyHeight() int {
	chrome := 2 // header + footer
	if m.Status != "" {
		chrome++
	}
	return max(1, m.Height-chrome)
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

// leadKeys are shown first because they are what an operator scans for; the rest follow sorted so a
// column stays a column between lines.
var leadKeys = []string{"route", "status", "intent", "confidence", "component", "state", "err", "duration_ms"}

// attrLine renders an event's attributes in a stable order.
func attrLine(attrs map[string]string) string {
	if len(attrs) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(attrs))
	parts := make([]string, 0, len(attrs))
	add := func(key string) {
		parts = append(parts, key+"="+attrs[key])
		seen[key] = true
	}
	for _, key := range leadKeys {
		if _, ok := attrs[key]; ok {
			add(key)
		}
	}
	rest := make([]string, 0, len(attrs))
	for key := range attrs {
		if seen[key] || key == "request_id" {
			continue
		}
		rest = append(rest, key)
	}
	sort.Strings(rest)
	for _, key := range rest {
		add(key)
	}
	return strings.Join(parts, " ")
}

// shortID trims a request id to something that fits a column without losing its distinguishing part.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "req_")
	if len(id) > 6 {
		return id[:6]
	}
	return id
}

func shortLevel(level string) string {
	switch strings.ToUpper(level) {
	case "WARN", "WARNING":
		return "WARN"
	case "ERROR":
		return "ERR "
	case "DEBUG":
		return "DBG "
	default:
		return "INFO"
	}
}

// Header is the status line: connection, filters, and whether the view is live.
func (m *Model) Header() string {
	state := "live"
	switch {
	case !m.Connected:
		state = "disconnected"
	case m.Paused:
		state = "PAUSED"
	}
	filter := eventFilters[m.eventIdx].label
	if level := levelFilters[m.levelIdx]; level != "" {
		filter += "/" + strings.ToLower(level)
	}
	if m.request != "" {
		filter += " req:" + shortID(m.request)
	}
	left := fmt.Sprintf(" patronus events  [%s]  filter:%s", state, filter)
	right := fmt.Sprintf("%d shown / %d seen ", len(m.visible()), m.seen)
	return pad(left, right, m.Width)
}

// Footer lists the keys, so the operator never has to remember them.
func (m *Model) Footer() string {
	return pad(" e:event l:level r:req space:pause j/k:scroll g/G:live c:clear", "q:quit ", m.Width)
}

// pad lays left and right against the edges of a width, truncating the left if they collide.
//
// Measured in RUNES, not bytes. The ellipsis is three bytes and one column, so byte math produced lines
// two bytes over the terminal width — which wraps, which shifts every row below it. Every other string
// here is ASCII, so rune count is the display width.
func pad(left, right string, width int) string {
	if width <= 0 {
		width = 80
	}
	l, r := []rune(left), []rune(right)
	if len(l)+len(r) < width {
		return left + strings.Repeat(" ", width-len(l)-len(r)) + right
	}
	// They collide. Keep the right (it is the short, important half — the count, or q:quit) and mark the
	// left as cut. Welding the two together produced "c:clq:quit", which reads as corruption rather than
	// as a narrow terminal.
	if len(r) >= width {
		return string(r[:width])
	}
	keep := width - len(r) - 1
	if keep <= 0 {
		return strings.Repeat(" ", width-len(r)) + right
	}
	return string(l[:keep]) + "…" + right
}

// Rows renders the visible event lines for the current viewport, oldest first.
//
// Returned as lines rather than one blob so the caller can colour them without re-parsing, which is the
// same mistake at a smaller scale as parsing a log format back.
func (m *Model) Rows() []Row {
	vis := m.visible()
	height := m.BodyHeight()

	end := len(vis) - m.offset
	end = min(len(vis), max(0, end))
	start := max(0, end-height)

	rows := make([]Row, 0, height)
	for _, e := range vis[start:end] {
		line := fmt.Sprintf("%s %s %-21s %s",
			e.Time.Local().Format("15:04:05.000"), shortLevel(e.Level), e.Event, attrLine(e.Attrs))
		if id := e.Attrs["request_id"]; id != "" {
			line += "  " + shortID(id)
		}
		if runes := []rune(line); m.Width > 0 && len(runes) > m.Width {
			line = string(runes[:m.Width])
		}
		rows = append(rows, Row{Text: line, Level: strings.ToUpper(e.Level)})
	}
	return rows
}

// Row is one rendered line plus the level the caller colours it by.
type Row struct {
	Text  string
	Level string
}

// StatusLine reports a connection problem, or "" when healthy.
func (m *Model) StatusLine() string { return m.Status }
