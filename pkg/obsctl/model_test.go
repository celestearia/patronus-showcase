package obsctl

import (
	"strings"
	"testing"
	"time"

	"patronus/pkg/obs"
)

func ev(name, level string, attrs map[string]string) obs.Event {
	if attrs == nil {
		attrs = map[string]string{}
	}
	return obs.Event{Time: time.Date(2026, 9, 25, 14, 35, 9, 846_000_000, time.UTC), Level: level, Event: name, Attrs: attrs}
}

func newModel(h int) *Model {
	m := New(1000)
	m.Width, m.Height = 120, h
	m.Connected = true
	return m
}

// The console's reason to exist: it keeps watching. Events arriving while it is open must appear without
// the operator doing anything.
func TestEventsAppearAsTheyArrive(t *testing.T) {
	m := newModel(10)
	if len(m.Rows()) != 0 {
		t.Fatal("a fresh console is not empty")
	}
	m.Add(ev("http.request", "INFO", map[string]string{"route": "/healthz", "status": "200"}))
	rows := m.Rows()
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if !strings.Contains(rows[0].Text, "route=/healthz") {
		t.Errorf("row lost its attributes: %s", rows[0].Text)
	}
}

// PAUSED MUST MEAN FROZEN. A console that keeps scrolling while the operator reads is worse than one
// that never paused, because they believe they are looking at a stable view.
func TestPauseFreezesTheView(t *testing.T) {
	m := newModel(10)
	m.Add(ev("first", "INFO", nil))
	m.Apply(" ")
	if !m.Paused {
		t.Fatal("space did not pause")
	}
	m.Add(ev("second", "INFO", nil))

	rows := m.Rows()
	if len(rows) != 1 || !strings.Contains(rows[0].Text, "first") {
		t.Errorf("the view moved while paused: %v", rowTexts(rows))
	}
	// Resuming starts following again.
	m.Apply(" ")
	m.Add(ev("third", "INFO", nil))
	if got := rowTexts(m.Rows()); len(got) != 2 || !strings.Contains(got[1], "third") {
		t.Errorf("resuming did not resume: %v", got)
	}
}

// Filters are cycled with ONE key, which is the whole point: an operator changes what they are watching
// without retyping a command.
func TestFilterCyclingChangesWhatIsShownAndWhatIsRequested(t *testing.T) {
	m := newModel(10)
	m.Add(ev("http.request", "INFO", map[string]string{"route": "/x"}))
	m.Add(ev("answer.complete", "INFO", map[string]string{"intent": "procedural"}))
	if len(m.Rows()) != 2 {
		t.Fatal("both events should show unfiltered")
	}

	if out := m.Apply("e"); out != Refilter {
		t.Errorf("cycling the event filter returned %v, want Refilter so the subscription is reopened", out)
	}
	event, _, _ := m.Filters()
	if event != "answer.complete" {
		t.Fatalf("first cycle selected %q, want answer.complete", event)
	}
	// Applied LOCALLY too, so the change is instant rather than waiting on a reconnect.
	rows := m.Rows()
	if len(rows) != 1 || !strings.Contains(rows[0].Text, "answer.complete") {
		t.Errorf("the local view did not narrow: %v", rowTexts(rows))
	}
}

func TestLevelCyclingNarrowsBySeverity(t *testing.T) {
	m := newModel(10)
	m.Add(ev("a", "INFO", nil))
	m.Add(ev("b", "WARN", nil))
	m.Add(ev("c", "ERROR", nil))

	m.Apply("l") // INFO
	if got := len(m.Rows()); got != 3 {
		t.Errorf("INFO showed %d rows, want all 3", got)
	}
	m.Apply("l") // WARN
	if got := len(m.Rows()); got != 2 {
		t.Errorf("WARN showed %d rows, want 2", got)
	}
	m.Apply("l") // ERROR
	if got := len(m.Rows()); got != 1 {
		t.Errorf("ERROR showed %d rows, want 1", got)
	}
	m.Apply("l") // back to all
	if got := len(m.Rows()); got != 3 {
		t.Errorf("cycling past ERROR did not return to all: %d rows", got)
	}
}

// Pinning a request is how an operator follows one answer's story without typing an id.
func TestRequestPinningAndRelease(t *testing.T) {
	m := newModel(10)
	m.Add(ev("http.request", "INFO", map[string]string{"request_id": "req_aaa", "route": "/x"}))
	m.Add(ev("answer.complete", "INFO", map[string]string{"request_id": "req_bbb"}))

	if out := m.Apply("r"); out != Refilter {
		t.Errorf("pinning returned %v, want Refilter", out)
	}
	if _, _, request := m.Filters(); request != "req_bbb" {
		t.Errorf("pinned %q, want the newest visible event's request req_bbb", request)
	}
	if got := m.Rows(); len(got) != 1 {
		t.Errorf("pinned view shows %d rows, want 1", len(got))
	}
	// Pressing it again releases, rather than requiring a different key to undo.
	m.Apply("r")
	if _, _, request := m.Filters(); request != "" {
		t.Errorf("second press did not release the pin: %q", request)
	}
	if got := len(m.Rows()); got != 2 {
		t.Errorf("releasing did not restore the full view: %d rows", got)
	}
}

// Scrolling back implies pausing: an operator reading history does not want the ground moving.
func TestScrollingBackPauses(t *testing.T) {
	m := newModel(5)
	for i := 0; i < 20; i++ {
		m.Add(ev("e", "INFO", map[string]string{"count": string(rune('a' + i%26))}))
	}
	if m.Paused {
		t.Fatal("following live should not be paused")
	}
	m.Apply("up")
	if !m.Paused {
		t.Error("scrolling back did not pause the view")
	}
	// G returns to live.
	m.Apply("G")
	if got := m.Rows(); len(got) != m.BodyHeight() {
		t.Errorf("G did not return to the newest page: %d rows", len(got))
	}
}

// Scroll must clamp at both ends rather than running off into empty space or negative offsets.
func TestScrollClampsAtBothEnds(t *testing.T) {
	m := newModel(5)
	for i := 0; i < 10; i++ {
		m.Add(ev("e", "INFO", nil))
	}
	for i := 0; i < 50; i++ {
		m.Apply("up") // far past the top
	}
	top := m.Rows()
	if len(top) == 0 {
		t.Fatal("scrolling to the top emptied the view")
	}
	for i := 0; i < 100; i++ {
		m.Apply("down") // far past the bottom
	}
	if m.offset != 0 {
		t.Errorf("offset %d after scrolling past the bottom, want 0", m.offset)
	}
}

// A console left open overnight must not grow without bound.
func TestBacklogIsBounded(t *testing.T) {
	m := New(50)
	m.Width, m.Height = 100, 10
	for i := 0; i < 500; i++ {
		m.Add(ev("e", "INFO", nil))
	}
	if len(m.events) != 50 {
		t.Errorf("backlog holds %d events, want the 50 cap", len(m.events))
	}
	// ...and the header still reports everything seen, so the cap is visible rather than silent.
	if !strings.Contains(m.Header(), "500 seen") {
		t.Errorf("header does not report the true count: %s", m.Header())
	}
}

// Columns must not wander between lines, or the display stops being scannable.
func TestAttributeOrderIsStableAcrossLines(t *testing.T) {
	m := newModel(10)
	m.Add(ev("http.request", "INFO", map[string]string{"status": "200", "route": "/a", "bytes": "5", "request_id": "req_1"}))
	m.Add(ev("http.request", "INFO", map[string]string{"bytes": "9", "request_id": "req_2", "route": "/b", "status": "404"}))

	keys := func(line string) []string {
		var out []string
		for _, field := range strings.Fields(line)[3:] {
			if i := strings.Index(field, "="); i > 0 {
				out = append(out, field[:i])
			}
		}
		return out
	}
	rows := m.Rows()
	a, b := keys(rows[0].Text), keys(rows[1].Text)
	if len(a) != len(b) {
		t.Fatalf("different key counts: %v vs %v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("column order differs: %v vs %v", a, b)
		}
	}
}

// Every line must fit the terminal, or wrapping destroys the layout the whole design rests on.
func TestRowsAreTruncatedToWidth(t *testing.T) {
	m := New(100)
	m.Width, m.Height = 40, 10
	m.Add(ev("answer.complete", "INFO", map[string]string{
		"intent": "procedural", "confidence": "high", "hits": "5", "generation_ms": "14587",
		"embed_ms": "44", "figure_anchor_ms": "213", "request_id": "req_abcdef123456",
	}))
	for _, row := range m.Rows() {
		if len(row.Text) > 40 {
			t.Errorf("row is %d chars, wider than the 40-col terminal: %s", len(row.Text), row.Text)
		}
	}
}

// Degenerate terminal sizes must not panic or produce negative slices.
func TestDegenerateSizes(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {1, 1}, {1, 2}, {200, 3}, {-5, -5}} {
		m := New(100)
		m.Width, m.Height = size[0], size[1]
		for i := 0; i < 5; i++ {
			m.Add(ev("e", "INFO", map[string]string{"route": "/x"}))
		}
		_ = m.Header()
		_ = m.Footer()
		if rows := m.Rows(); len(rows) > max(1, size[1]) {
			t.Errorf("size %v produced %d rows", size, len(rows))
		}
	}
}

// The quit keys must both work — ctrl-c arrives as a byte because raw mode disables ISIG.
func TestQuitKeys(t *testing.T) {
	for _, key := range []Key{"q", "ctrl-c"} {
		if got := New(10).Apply(key); got != Quit {
			t.Errorf("key %q returned %v, want Quit", key, got)
		}
	}
}

// The header must say what state the view is in — a stale-looking console with no explanation is the
// worst failure mode for a tool an operator is trusting to be live.
func TestHeaderReportsState(t *testing.T) {
	m := newModel(10)
	if !strings.Contains(m.Header(), "live") {
		t.Errorf("connected+following should read live: %s", m.Header())
	}
	m.Apply(" ")
	if !strings.Contains(m.Header(), "PAUSED") {
		t.Errorf("paused state not shown: %s", m.Header())
	}
	m.Apply(" ")
	m.Connected = false
	if !strings.Contains(m.Header(), "disconnected") {
		t.Errorf("disconnected state not shown: %s", m.Header())
	}
}

// Clear empties the view without ending the session.
func TestClear(t *testing.T) {
	m := newModel(10)
	m.Add(ev("a", "INFO", nil))
	m.Apply("c")
	if len(m.Rows()) != 0 {
		t.Error("c did not clear the view")
	}
	m.Add(ev("b", "INFO", nil))
	if len(m.Rows()) != 1 {
		t.Error("the console stopped accepting events after a clear")
	}
}

func rowTexts(rows []Row) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Text)
	}
	return out
}

// The viewport must show DIFFERENT events as it scrolls, not merely clamp its index. A clamp-only bug
// keeps the same page on screen while the offset changes, which looks like a frozen console.
func TestScrollingActuallyMovesThroughHistory(t *testing.T) {
	m := New(1000)
	m.Width, m.Height = 120, 5 // bodyHeight 3
	for i := 0; i < 12; i++ {
		m.Add(ev("e", "INFO", map[string]string{"component": string(rune('a' + i))}))
	}
	newest := rowTexts(m.Rows())
	if len(newest) != 3 {
		t.Fatalf("viewport shows %d rows, want 3", len(newest))
	}
	// The newest page must end on the last event added.
	if !strings.Contains(newest[2], "component=l") {
		t.Fatalf("live view is not at the newest event: %v", newest)
	}

	m.Apply("pgup")
	older := rowTexts(m.Rows())
	if len(older) != 3 {
		t.Fatalf("scrolled viewport shows %d rows, want 3", len(older))
	}
	if older[0] == newest[0] {
		t.Errorf("pgup did not move through history: still %v", older)
	}
	// And the scrolled page must be strictly older.
	if !strings.Contains(older[2], "component=i") {
		t.Errorf("pgup landed on %v, expected the page ending at component=i", older)
	}

	// Paging back down returns to the newest page.
	m.Apply("pgdn")
	if back := rowTexts(m.Rows()); back[2] != newest[2] {
		t.Errorf("pgdn did not return to the live page: %v vs %v", back, newest)
	}
}

// A pinned request that matches nothing must render an empty view, not the unfiltered stream — silently
// widening a filter is how an operator ends up reading the wrong request's story.
func TestPinnedRequestWithNoMatchesShowsNothing(t *testing.T) {
	m := newModel(10)
	m.Add(ev("http.request", "INFO", map[string]string{"request_id": "req_aaa"}))
	m.SetRequest("req_does_not_exist")
	if got := m.Rows(); len(got) != 0 {
		t.Errorf("a non-matching pin showed %d rows: %v", len(got), rowTexts(got))
	}
	if !strings.Contains(m.Header(), "req:") {
		t.Errorf("the header does not show the active pin: %s", m.Header())
	}
}

// Events with no attributes at all must still render — subsystem and heartbeat-ish events are sparse.
func TestSparseEventsRender(t *testing.T) {
	m := newModel(10)
	m.Add(obs.Event{Time: time.Now(), Level: "INFO", Event: "bare"})
	rows := m.Rows()
	if len(rows) != 1 || !strings.Contains(rows[0].Text, "bare") {
		t.Errorf("an attribute-less event did not render: %v", rowTexts(rows))
	}
}

// The header and footer must always fit exactly one line, or the layout shifts and the footer walks.
func TestHeaderAndFooterAreExactlyOneWidth(t *testing.T) {
	for _, width := range []int{20, 40, 80, 200} {
		m := New(10)
		m.Width, m.Height = width, 10
		m.SetRequest("req_abcdefghijklmnop")
		for _, line := range []string{m.Header(), m.Footer()} {
			// Runes, not bytes: the ellipsis is 3 bytes and 1 column, and it is the COLUMN count that
			// decides whether the line wraps.
			if got := len([]rune(line)); got != width {
				t.Errorf("width %d produced a %d-column line: %q", width, got, line)
			}
		}
	}
}

// REGRESSION — seen in a live pty run at 80 columns: the footer rendered as "c:clq:quit", because pad
// welded a truncated left half straight onto the right half. That reads as corruption, not as a narrow
// terminal, and an operator cannot tell which it is.
func TestCollidingHeaderHalvesTruncateVisibly(t *testing.T) {
	m := New(10)
	m.Width, m.Height = 30, 10 // far too narrow for the footer
	footer := m.Footer()
	if got := len([]rune(footer)); got != 30 {
		t.Fatalf("footer is %d columns at width 30: %q", got, footer)
	}
	if !strings.Contains(footer, "…") {
		t.Errorf("a truncated footer is not marked as truncated: %q", footer)
	}
	if strings.Contains(footer, "c:clq") {
		t.Errorf("the halves were welded together again: %q", footer)
	}
	// The right half must survive intact — it is the short, important one.
	if !strings.Contains(footer, "q:quit") {
		t.Errorf("q:quit was lost to truncation: %q", footer)
	}
}

// At a normal 80 columns nothing should be truncated at all.
func TestFooterFitsAnEightyColumnTerminal(t *testing.T) {
	m := New(10)
	m.Width, m.Height = 80, 24
	if footer := m.Footer(); strings.Contains(footer, "…") {
		t.Errorf("the footer does not fit 80 columns: %q", footer)
	}
}

// REGRESSION — seen in a live pty run: pressing the filter key showed "4 shown / 20 seen" with every
// answer listed twice. The daemon replays a backlog on each /stream connect, so a refilter that kept the
// previous events duplicated all of them.
func TestRefilterClearsTheOldBacklog(t *testing.T) {
	m := newModel(20)
	m.Add(ev("answer.complete", "INFO", map[string]string{"intent": "procedural"}))
	m.Add(ev("http.request", "INFO", map[string]string{"route": "/x"}))

	if out := m.Apply("e"); out != Refilter {
		t.Fatalf("expected Refilter, got %v", out)
	}
	m.ResetForRefilter()
	if got := len(m.Rows()); got != 0 {
		t.Fatalf("%d rows survived the refilter; the replayed backlog would double them", got)
	}
	// The replayed backlog then arrives and is the only copy.
	m.Add(ev("answer.complete", "INFO", map[string]string{"intent": "procedural"}))
	if got := len(m.Rows()); got != 1 {
		t.Errorf("after replay the view holds %d rows, want 1", got)
	}
}

// REGRESSION: the status line USED to be rendered in the footer's place, so the moment anything went
// wrong the key hints vanished — including q:quit, at the exact moment an operator is most likely to be
// stuck and looking for the way out. It now gets its own row, which the body must pay for.
func TestTheStatusLineCostsABodyRowNotTheFooter(t *testing.T) {
	m := New(100)
	m.Width, m.Height = 80, 24

	healthy := m.BodyHeight()
	if healthy != 22 { // 24 - header - footer
		t.Fatalf("body height %d on a 24-row terminal, want 22", healthy)
	}
	m.Status = "daemon unreachable — retrying"
	if got := m.BodyHeight(); got != healthy-1 {
		t.Errorf("body height %d with a status line, want %d — the frame will not be one screen",
			got, healthy-1)
	}
	// The footer is still there to be drawn, which is the whole point.
	if !strings.Contains(m.Footer(), "q:quit") {
		t.Error("the footer lost q:quit")
	}
}

// The frame must be exactly one screen in both states, or the terminal scrolls and every row shifts.
func TestAFrameIsExactlyOneScreenWithAndWithoutAStatus(t *testing.T) {
	for _, status := range []string{"", "daemon unreachable — retrying"} {
		m := New(500)
		m.Width, m.Height = 80, 24
		for i := 0; i < 200; i++ {
			m.Add(obs.Event{Time: time.Now(), Level: "INFO", Event: "http.request"})
		}
		m.Status = status
		// header + body + (status?) + footer
		lines := 1 + m.BodyHeight() + 1
		if status != "" {
			lines++
		}
		if lines != m.Height {
			t.Errorf("status=%q renders %d lines on a %d-row terminal", status, lines, m.Height)
		}
		if rows := len(m.Rows()); rows > m.BodyHeight() {
			t.Errorf("status=%q: %d rows exceeds the %d-row body", status, rows, m.BodyHeight())
		}
	}
}

// A terminal too short to hold any body must still not produce a negative or zero body.
func TestATinyTerminalStillLeavesABodyRow(t *testing.T) {
	for _, h := range []int{0, 1, 2, 3} {
		m := New(10)
		m.Width, m.Height = 80, h
		m.Status = "daemon unreachable — retrying"
		if got := m.BodyHeight(); got < 1 {
			t.Errorf("height %d gave body height %d", h, got)
		}
	}
}
