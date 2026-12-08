// Brutal table over the TUI shell's key handling, written as "assume it is wrong".
//
// The highest-value cases here are the ones about not trapping the operator: the console owns almost every
// key, so if pane switching does not take precedence an operator who opens the console can never leave it,
// and its "q" quits the whole program from inside any pane. Those are the bugs a paned TUI actually has.
package tui

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"patronus/pkg/obs"

	"patronus/pkg/obsctl"
)

func newModel() *Model { return New(obsctl.New(100)) }

func withSources(rows ...SourceRow) *Model {
	m := newModel()
	m.pane = PaneSources
	m.SetSources(rows)
	return m
}

var (
	salesforce = SourceRow{ID: "salesforce", Label: "Salesforce", Kind: "case", Implemented: true}
	zendesk    = SourceRow{ID: "zendesk", Label: "Zendesk", Kind: "case", Reason: "needs a connector: API-token auth"}
	zammad     = SourceRow{ID: "zammad", Label: "Zammad", Kind: "case", Implemented: true, SelfHosted: true}
)

func TestPaneSwitchingBeatsTheActivePane(t *testing.T) {
	m := newModel()
	if m.Pane() != PaneHome {
		t.Fatalf("the TUI must open on its own home pane, not a scrolling log, got %v", m.Pane())
	}
	// Digits switch panes even from the console, whose own Apply would otherwise consume them as filters.
	for i, want := range []Pane{PaneHome, PaneConsole, PaneSources, PaneCorpora, PaneSettings, PaneShell} {
		key := obsctl.Key(string(rune('1' + i)))
		if got := m.Apply(key); got != Redraw {
			t.Errorf("Apply(%q) = %v, want Redraw", key, got)
		}
		if m.Pane() != want {
			t.Errorf("Apply(%q) landed on %v, want %v", key, m.Pane(), want)
		}
	}
	// Tab cycles and wraps, so an operator who does not know the numbers is never stuck.
	m.pane = PaneShell
	if m.Apply("tab"); m.Pane() != PaneHome {
		t.Errorf("tab from the last pane = %v, want it to wrap to home", m.Pane())
	}
	// A digit with no pane behind it must do nothing rather than land somewhere surprising.
	m.pane = PaneSources
	m.Apply("9")
	if m.Pane() != PaneSources {
		t.Errorf("an out-of-range digit moved the pane to %v", m.Pane())
	}
}

// TestConsoleStillOwnsItsKeys: the console pane must behave exactly as the standalone viewer does, or an
// operator has to learn two consoles.
func TestConsoleStillOwnsItsKeys(t *testing.T) {
	m := newModel()
	m.pane = PaneConsole
	if got := m.Apply(" "); got != Redraw {
		t.Errorf("space in the console = %v, want Redraw (it pauses)", got)
	}
	if !m.Console().Paused {
		t.Error("space did not reach the console model — the pane is not delegating")
	}
	// The console's own quit becomes the shell's quit.
	m.pane = PaneConsole
	if got := m.Apply("q"); got != Quit {
		t.Errorf("q in the console = %v, want Quit", got)
	}
	// And its refilter is passed up so the caller reopens the subscription.
	m2 := newModel()
	m2.pane = PaneConsole
	if got := m2.Apply("e"); got != Redraw && got != Refilter {
		t.Errorf("a console filter key = %v, want it handled by the console", got)
	}
}

func TestSourcesPaneNavigation(t *testing.T) {
	m := withSources(salesforce, zendesk, zammad)
	if m.Cursor() != 0 {
		t.Fatalf("cursor starts at %d, want 0", m.Cursor())
	}
	m.Apply("down")
	m.Apply("j") // vim keys too
	if m.Cursor() != 2 {
		t.Errorf("cursor = %d after two downs, want 2", m.Cursor())
	}
	// It must stop at the ends rather than wrap or run off: a wrapping cursor plus a toggle key is how you
	// switch the wrong source.
	m.Apply("down")
	m.Apply("down")
	if m.Cursor() != 2 {
		t.Errorf("cursor ran past the last row to %d", m.Cursor())
	}
	for range 5 {
		m.Apply("up")
	}
	if m.Cursor() != 0 {
		t.Errorf("cursor ran past the first row to %d", m.Cursor())
	}
	// An empty listing must not produce a negative cursor or panic on a toggle.
	empty := withSources()
	empty.Apply("down")
	empty.Apply("up")
	if got := empty.Apply(" "); got != Redraw {
		t.Errorf("toggling an empty list = %v, want Redraw", got)
	}
	if _, ok := empty.Selected(); ok {
		t.Error("an empty list must select nothing")
	}
}

// TestSetSourcesClampsRatherThanResets: a refresh arriving mid-navigation must not move the operator's
// cursor to a different row than the one they were about to toggle.
func TestSetSourcesClampsRatherThanResets(t *testing.T) {
	m := withSources(salesforce, zendesk, zammad)
	m.Apply("down")
	m.Apply("down") // on zammad
	m.SetSources([]SourceRow{salesforce, zendesk, zammad})
	if m.Cursor() != 2 {
		t.Errorf("a refresh moved the cursor to %d; it must stay where the operator put it", m.Cursor())
	}
	// A shorter list clamps to the last row rather than leaving the cursor out of range.
	m.SetSources([]SourceRow{salesforce})
	if m.Cursor() != 0 {
		t.Errorf("cursor = %d after the list shrank, want it clamped to 0", m.Cursor())
	}
	if row, ok := m.Selected(); !ok || row.ID != "salesforce" {
		t.Errorf("Selected() = (%+v, %v) after clamping", row, ok)
	}
}

// TestToggleRefusesWhatTheGatewayWouldRefuse. The gateway's refusal is authoritative and still runs; this is
// about telling the operator immediately, with the reason the listing already carries.
func TestToggleRefusesWhatTheGatewayWouldRefuse(t *testing.T) {
	m := withSources(zendesk)
	if got := m.Apply(" "); got != Redraw {
		t.Fatalf("activating a provider with no connector = %v, want no Toggle", got)
	}
	text, failed := m.Status()
	if !failed || !strings.Contains(text, "connector") {
		t.Errorf("status = (%q, failed=%v), want the gateway's own reason", text, failed)
	}

	// Self-hosted with no URL: there is nothing to point at, so say so rather than POST a doomed request.
	m = withSources(zammad)
	if got := m.Apply(" "); got != Redraw {
		t.Fatalf("activating a self-hosted provider with no URL = %v, want no Toggle", got)
	}
	if text, failed := m.Status(); !failed || !strings.Contains(text, "instance URL") {
		t.Errorf("status = (%q, failed=%v), want it to ask for the instance URL", text, failed)
	}

	// With a URL it goes through.
	configured := zammad
	configured.BaseURL = "https://support.acme.com"
	m = withSources(configured)
	if got := m.Apply(" "); got != Toggle {
		t.Errorf("a configured self-hosted provider = %v, want Toggle", got)
	}

	// An implemented provider toggles on.
	m = withSources(salesforce)
	if got := m.Apply(" "); got != Toggle {
		t.Errorf("activating salesforce = %v, want Toggle", got)
	}

	// DEACTIVATION IS NEVER BLOCKED, even for a provider with no connector — the same rule the API applies,
	// so a row left by an older build can always be cleared.
	active := zendesk
	active.Active = true
	m = withSources(active)
	if got := m.Apply(" "); got != Toggle {
		t.Errorf("deactivating an unbuilt provider = %v, want Toggle — switching off must never be blocked", got)
	}
}

func TestStatusAndErrorNeverRenderAsEachOther(t *testing.T) {
	m := withSources(salesforce)
	m.SetStatus("activated salesforce")
	if text, failed := m.Status(); failed || text != "activated salesforce" {
		t.Errorf("Status() = (%q, %v), want a success", text, failed)
	}
	m.SetError("refused")
	if text, failed := m.Status(); !failed || text != "refused" {
		t.Errorf("SetError did not replace the success: (%q, %v)", text, failed)
	}
	m.SetStatus("ok again")
	if _, failed := m.Status(); failed {
		t.Error("SetStatus did not clear the previous error — a stale failure would sit under a success")
	}
	// A keypress clears the previous result, so the footer always describes the current action.
	m.SetError("old failure")
	m.Apply("down")
	if text, _ := m.Status(); text != "" {
		t.Errorf("a keypress left the stale result %q in the footer", text)
	}
}

func TestReloadAndShellAndQuit(t *testing.T) {
	for _, pane := range []Pane{PaneSources, PaneCorpora, PaneSettings, PaneShell} {
		m := newModel()
		m.pane = pane
		if got := m.Apply("r"); got != Reload {
			t.Errorf("r in %v = %v, want Reload", pane, got)
		}
		if got := m.Apply("q"); got != Quit {
			t.Errorf("q in %v = %v, want Quit", pane, got)
		}
	}
	// Enter opens the shell only from the shell pane — never as a side effect of enter elsewhere.
	m := newModel()
	m.pane = PaneShell
	if got := m.Apply("enter"); got != OpenShell {
		t.Errorf("enter in the shell pane = %v, want OpenShell", got)
	}
	m.pane = PaneCorpora
	if got := m.Apply("enter"); got == OpenShell {
		t.Error("enter opened the admin shell from the corpora pane")
	}
	// ctrl-c quits from anywhere, including mid-navigation in sources.
	m2 := withSources(salesforce)
	if got := m2.Apply("ctrl-c"); got != Quit {
		t.Errorf("ctrl-c = %v, want Quit", got)
	}
}

// TestShellIsNotTheFirstPane: the admin PTY is a remote shell, so an operator should have to go looking for
// it rather than land on it.
func TestShellIsNotTheFirstPane(t *testing.T) {
	if panes[0] != PaneHome {
		t.Fatal("the TUI must open on its own home pane")
	}
	if panes[len(panes)-1] != PaneShell {
		t.Error("the admin shell should be the last pane, not somewhere an operator tabs into by accident")
	}
	if New(obsctl.New(10)).Pane() != PaneHome {
		t.Error("the TUI must open on home, not on a scrolling log")
	}
}

func TestHeaderAndFooterDescribeTheVisiblePane(t *testing.T) {
	m := newModel()
	m.SetSize(120, 40)
	header := m.Header()
	for _, want := range []string{"home", "console", "sources", "corpora", "settings", "shell"} {
		if !strings.Contains(header, want) {
			t.Errorf("header %q is missing pane %q", header, want)
		}
	}
	if !strings.Contains(header, "[1 home]") {
		t.Errorf("header %q does not mark the visible pane", header)
	}
	m.Apply(obsctl.Key(paneKey(PaneSources)))
	if !strings.Contains(m.Header(), "["+paneKey(PaneSources)+" sources]") {
		t.Errorf("header %q did not follow the pane switch", m.Header())
	}
	// The footer must advertise keys that actually work in THIS pane.
	if !strings.Contains(m.Footer(), "toggle") {
		t.Errorf("the sources footer %q does not mention toggling", m.Footer())
	}
	m.Apply(obsctl.Key(paneKey(PaneConsole)))
	if !strings.Contains(m.Footer(), "pause") {
		t.Errorf("the console footer %q does not mention the console's keys", m.Footer())
	}
	m.Apply(obsctl.Key(paneKey(PaneSources)))
	m.SetError("nope")
	if !strings.Contains(m.Footer(), "refused · nope") {
		t.Errorf("footer %q does not surface the failure", m.Footer())
	}
}

// --- pane rendering ------------------------------------------------------------------------------------
//
// Rendering is data here, so these assert the three things a pane can get wrong without anyone noticing:
// showing an unavailable thing as fine, showing an empty pane when the data simply failed to arrive, and
// losing the cursor so the operator cannot tell which row space would toggle.

func TestSourceRowsDistinguishOnAvailableAndUnbuildable(t *testing.T) {
	active := salesforce
	active.Active = true
	m := withSources(active, SourceRow{ID: "outlook", Label: "Outlook", Kind: "email", Implemented: true}, zendesk)
	text := rowText(m.PaneRows())

	if !strings.Contains(text, "ACTIVE") || !strings.Contains(text, "salesforce") {
		t.Errorf("an active source is not marked active:\n%s", text)
	}
	// Available-but-off and not-buildable must not look the same.
	if !strings.Contains(text, "n/a") {
		t.Errorf("a provider with no connector is not distinguished:\n%s", text)
	}
	if !strings.Contains(text, "needs a connector") {
		t.Errorf("the reason is not shown, so the row is a mystery:\n%s", text)
	}
	// The cursor must be visible, or space toggles something the operator cannot identify.
	if !strings.Contains(text, "> ") {
		t.Errorf("no cursor is rendered:\n%s", text)
	}
	// The row with the cursor is the one Selected() reports — they must not disagree.
	m.Apply("down")
	row, ok := m.Selected()
	if !ok || row.ID != "outlook" {
		t.Fatalf("Selected() = (%+v, %v) after one down", row, ok)
	}
	moved := rowText(m.PaneRows())
	if !strings.Contains(moved, "> ") || strings.Index(moved, "> ") == strings.Index(text, "> ") {
		t.Error("the rendered cursor did not follow Selected()")
	}
}

func TestEmptyPanesSayTheyAreEmptyRatherThanRenderingNothing(t *testing.T) {
	// A pane that renders zero rows is indistinguishable from one whose data never arrived, and the
	// operator reads it as "there are none".
	for _, pane := range []Pane{PaneSources, PaneCorpora, PaneSettings} {
		m := newModel()
		m.pane = pane
		rows := m.PaneRows()
		if len(rows) == 0 {
			t.Errorf("%v renders nothing when empty", pane)
			continue
		}
		text := rowText(rows)
		if !strings.Contains(text, "reload") {
			t.Errorf("%v does not tell the operator how to retry:\n%s", pane, text)
		}
		if rows[0].Level != "WARN" {
			t.Errorf("%v renders an empty state as if it were normal (first row: %+v)", pane, rows[0])
		}
	}
}

func TestCorpusRowsMarkAnUnavailableCorpusAsDown(t *testing.T) {
	m := newModel()
	m.pane = PaneCorpora
	m.SetCorpora([]CorpusLine{
		{ID: "corpus-docs", Role: "primary", Kind: "docs", Available: true, Detail: "6256 chunks", Chunks: 6256},
		{ID: "corpus-email", Role: "escalation", Kind: "email", Available: false, Detail: "no file at /x.db"},
	})
	rows := m.PaneRows()
	text := rowText(rows)
	if !strings.Contains(text, "DOWN") || !strings.Contains(text, "no file at") {
		t.Errorf("an unavailable corpus is not surfaced:\n%s", text)
	}
	// It must be an ERROR level, or the renderer colours a broken corpus like a healthy one.
	var sawError bool
	for _, row := range rows {
		if strings.Contains(row.Text, "corpus-email") && row.Level == "ERROR" {
			sawError = true
		}
	}
	if !sawError {
		t.Error("the unavailable corpus is not levelled as an error")
	}
}

// TestSettingsPaneSaysItIsReadOnly: a pane that looks editable and is not wastes an operator's time, and
// one that silently drops their edit is worse.
func TestSettingsPaneSaysItIsReadOnly(t *testing.T) {
	m := newModel()
	m.pane = PaneSettings
	m.SetSettings([]SettingLine{
		{Key: "retrieval.hier_text_k", Value: "8", Source: "default"},
		{Key: "admin_passcode", Value: "configured", Source: "deployment", Locked: true},
	})
	text := rowText(m.PaneRows())
	if !strings.Contains(text, "read-only") {
		t.Errorf("the settings pane does not say it cannot be edited here:\n%s", text)
	}
	if !strings.Contains(text, "locked") {
		t.Errorf("a deployment floor is not marked locked:\n%s", text)
	}
	// A secret must render as presence, never as a value — the gateway guarantees this and the pane must
	// not undo it by printing something else.
	if strings.Contains(text, "hunter2") {
		t.Error("a secret value appeared in the settings pane")
	}
}

// TestShellPaneWarnsBeforeItIsOpened: this pane is a remote root shell.
func TestShellPaneWarnsBeforeItIsOpened(t *testing.T) {
	m := newModel()
	m.pane = PaneShell
	rows := m.PaneRows()
	text := rowText(rows)
	if !strings.Contains(strings.ToLower(text), "pty") || !strings.Contains(strings.ToLower(text), "rce") {
		t.Errorf("the shell pane does not say what it is:\n%s", text)
	}
	// It must name the way OUT before the operator goes in — a passthrough with no visible exit is a trap.
	if !strings.Contains(text, "ctrl-]") {
		t.Errorf("the shell pane does not say how to detach:\n%s", text)
	}
	// And it must no longer claim it is unavailable: it is wired.
	if strings.Contains(strings.ToLower(text), "not wired") || strings.Contains(strings.ToLower(text), "web admin") {
		t.Errorf("the shell pane still says it is unavailable:\n%s", text)
	}
	// IT MUST NOT CLAIM THE SHELL SURVIVES A DETACH. It does not: closing the stream is what the gateway
	// watches, and HandleStream defers sess.Close(). An earlier version of this copy said "leaving the shell
	// running", which was caught by reading the audit trail after a real detach — admin.shell.close fires
	// immediately. An operator who believes a long command keeps going would lose it.
	lower := strings.ToLower(text)
	// The forbidden claim is that the SHELL survives — not the phrase "keeps running", which the accurate
	// copy uses for the processes the shell launched. Guarding the phrase rather than the claim made these
	// two assertions contradict each other.
	for _, falseClaim := range []string{"leaving the shell running", "the shell keeps running", "shell stays running", "reattach"} {
		if strings.Contains(lower, falseClaim) {
			t.Errorf("the shell pane claims %q, but the shell is killed on detach:\n%s", falseClaim, text)
		}
	}
	if !strings.Contains(lower, "cannot be resumed") {
		t.Errorf("the shell pane does not say the session cannot be resumed:\n%s", text)
	}
	// MEASURED, not assumed: the gateway's Close kills the shell PROCESS, not its process group, so a
	// command the shell started outlives the detach. An operator told only "the session ends" would assume
	// their job was killed; one told only "the shell keeps running" would assume they could come back.
	// Both were written here before a real detach was run and the child process looked for.
	if !strings.Contains(lower, "keeps running") {
		t.Errorf("the shell pane does not warn that launched processes outlive the detach:\n%s", text)
	}
	if rows[0].Level != "WARN" {
		t.Error("the shell pane's warning is not levelled as a warning")
	}
}

func TestConsolePaneRendersFromTheConsoleModel(t *testing.T) {
	m := newModel()
	m.pane = PaneConsole
	// With a LIVE stream the console pane must NOT render its own rows — it renders from the delegated
	// model, so it is the same view as the standalone console rather than a second one that can drift. (It
	// does substitute an explanation when the stream is DOWN and there is nothing to show; that case is
	// covered by TestConsolePaneExplainsAnEmptyStream.)
	m.SetConsoleStream(true, "")
	if rows := m.PaneRows(); rows != nil {
		t.Errorf("the console pane rendered its own rows (%d); it must use the console model", len(rows))
	}
}

func rowText(rows []obsctl.Row) string {
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, row.Text)
	}
	return strings.Join(parts, "\n")
}

// TestNilConsoleDoesNotPanic. The admin panes are useful without the event daemon, and a TUI that dies on
// the first keypress is a worse failure than one that says the console is absent.
//
// Found by my own end-to-end driver passing New(nil): every console key dereferenced a nil pointer, and so
// did rendering the console pane. Nothing in the suite had exercised that because every other test attaches
// a console.
func TestNilConsoleDoesNotPanic(t *testing.T) {
	for _, key := range []obsctl.Key{" ", "e", "l", "up", "down", "r", "x"} {
		m := New(nil)
		m.pane = PaneConsole
		if got := m.Apply(key); got != Redraw {
			t.Errorf("Apply(%q) with no console = %v, want Redraw", key, got)
		}
	}
	// The shell's own keys must still work with no console attached.
	consoleless := New(nil)
	consoleless.pane = PaneConsole
	if got := consoleless.Apply("q"); got != Quit {
		t.Errorf("q with no console = %v, want Quit", got)
	}
	if got := New(nil).Apply("ctrl-c"); got != Quit {
		t.Errorf("ctrl-c with no console = %v, want Quit", got)
	}
	m := New(nil)
	m.Apply(obsctl.Key(paneKey(PaneSources)))
	if m.Pane() != PaneSources {
		t.Error("pane switching broke with no console attached")
	}

	// The console pane must render an explanation rather than nothing.
	absent := New(nil)
	absent.pane = PaneConsole
	rows := absent.PaneRows()
	if len(rows) == 0 {
		t.Fatal("the console pane renders nothing with no console — the caller would draw an empty screen")
	}
	if !strings.Contains(rows[0].Text, "no event console") || rows[0].Level != "WARN" {
		t.Errorf("the console pane does not say the console is absent: %+v", rows[0])
	}
	// And it must say the rest still works, or an operator assumes the whole TUI is broken.
	if !strings.Contains(rows[0].Text, "admin panes still work") {
		t.Errorf("the message does not say what still works: %q", rows[0].Text)
	}
}

// --- the home pane -------------------------------------------------------------------------------------

// TestHomeIsTheLandingPane: a scrolling log is a poor first thing to meet — it says what is happening
// without saying what you are looking at.
func TestHomeIsTheLandingPane(t *testing.T) {
	m := newModel()
	if m.Pane() != PaneHome {
		t.Fatalf("the TUI opens on %v, want home", m.Pane())
	}
	text := rowText(m.PaneRows())
	if !strings.Contains(text, "PATRONUS") {
		t.Errorf("home does not identify itself:\n%s", text)
	}
}

// TestHomeMenuNumbersMatchTheRealPaneKeys is the regression for a menu that lied. Adding the home pane
// shifted every other pane by one, and the hand-written list still told operators console was [1].
func TestHomeMenuNumbersMatchTheRealPaneKeys(t *testing.T) {
	m := newModel()
	text := rowText(m.PaneRows())
	for i, pane := range panes {
		if pane == PaneHome {
			continue // home does not list itself
		}
		want := fmt.Sprintf("%d  %-9s", i+1, pane.Title())
		if !strings.Contains(text, want) {
			t.Errorf("the home menu is missing %q:\n%s", want, text)
		}
		// And the number it advertises must actually switch to that pane.
		probe := newModel()
		probe.Apply(obsctl.Key(fmt.Sprintf("%d", i+1)))
		if probe.Pane() != pane {
			t.Errorf("the menu says %d is %v, but that key lands on %v", i+1, pane, probe.Pane())
		}
	}
	// Every pane must carry a blurb, or the menu is a list of bare words.
	for _, pane := range panes {
		if pane.Blurb() == "" {
			t.Errorf("pane %v has no description for the menu", pane)
		}
	}
}

// TestHomeSummarisesWithoutInventing: anything not loaded says so rather than rendering a confident zero.
func TestHomeSummarisesWithoutInventing(t *testing.T) {
	m := newModel()
	empty := rowText(m.PaneRows())
	if !strings.Contains(empty, "not read yet") {
		t.Errorf("home claims to know things it has not fetched:\n%s", empty)
	}
	// The hints must name the key that actually loads them.
	if !strings.Contains(empty, "press "+paneKey(PaneCorpora)) || !strings.Contains(empty, "press "+paneKey(PaneSources)) {
		t.Errorf("home's hints do not name the real pane keys:\n%s", empty)
	}

	m.SetCorpora([]CorpusLine{{ID: "corpus-docs", Role: "primary", Available: true, Detail: "6256 chunks", Chunks: 6256}})
	active := salesforce
	active.Active = true
	m.SetSources([]SourceRow{active, zendesk})
	loaded := rowText(m.PaneRows())
	if !strings.Contains(loaded, "6256 chunks") {
		t.Errorf("home does not surface the corpus:\n%s", loaded)
	}
	if !strings.Contains(loaded, "salesforce") {
		t.Errorf("home does not name the active source:\n%s", loaded)
	}
	// An unbuilt provider is counted, not listed as if it were working.
	if !strings.Contains(loaded, "once built") {
		t.Errorf("home does not mention sources that are not built yet:\n%s", loaded)
	}
}

// TestHomeRaisesTheFailuresThatMatter: the corpus is the one fact worth interrupting for.
func TestHomeRaisesTheFailuresThatMatter(t *testing.T) {
	t.Run("an unavailable primary is an error", func(t *testing.T) {
		m := newModel()
		m.SetCorpora([]CorpusLine{{ID: "corpus-docs", Role: "primary", Available: false, Detail: "no file at /x.db"}})
		rows := m.PaneRows()
		if !strings.Contains(rowText(rows), "UNAVAILABLE") || !strings.Contains(rowText(rows), "no file at") {
			t.Errorf("home hides a broken corpus:\n%s", rowText(rows))
		}
		assertLevel(t, rows, "UNAVAILABLE", "ERROR")
	})

	t.Run("no primary at all is an error", func(t *testing.T) {
		m := newModel()
		m.SetCorpora([]CorpusLine{{ID: "corpus-email", Role: "escalation", Available: true, Detail: "ok"}})
		rows := m.PaneRows()
		if !strings.Contains(rowText(rows), "NO PRIMARY") {
			t.Errorf("home does not notice there is nothing to ground an answer in:\n%s", rowText(rows))
		}
		assertLevel(t, rows, "NO PRIMARY", "ERROR")
	})

	t.Run("no active sources is a warning, not silence", func(t *testing.T) {
		m := newModel()
		m.SetSources([]SourceRow{salesforce})
		rows := m.PaneRows()
		if !strings.Contains(rowText(rows), "none active") {
			t.Errorf("home does not say nothing is switched on:\n%s", rowText(rows))
		}
		assertLevel(t, rows, "none active", "WARN")
	})

	t.Run("an absent console is normal, not broken", func(t *testing.T) {
		rows := New(nil).PaneRows()
		text := rowText(rows)
		if !strings.Contains(text, "admin panes still work") {
			t.Errorf("home reads as broken when only the event daemon is absent:\n%s", text)
		}
		assertLevel(t, rows, "no event console", "WARN") // a warning, never an error
	})

	t.Run("an unreachable daemon is a warning that says how to fix it", func(t *testing.T) {
		m := newModel()
		m.SetConsoleStream(false, "no event daemon at 127.0.0.1:8010 — start it with: make obsd")
		rows := m.PaneRows()
		assertLevel(t, rows, "no event daemon", "WARN")
		if !strings.Contains(rowText(rows), "make obsd") {
			t.Errorf("home does not say how to fix an unreachable daemon:\n%s", rowText(rows))
		}
	})
}

func assertLevel(t *testing.T, rows []obsctl.Row, contains, wantLevel string) {
	t.Helper()
	for _, row := range rows {
		if strings.Contains(row.Text, contains) {
			if row.Level != wantLevel {
				t.Errorf("row %q has level %q, want %q", row.Text, row.Level, wantLevel)
			}
			return
		}
	}
	t.Errorf("no row contains %q", contains)
}

// --- the event stream's real state ---------------------------------------------------------------------

// TestConsoleStateReflectsTheSTREAMNotTheModel is the regression for a status that answered the wrong
// question. Home reported "console attached" whenever a console MODEL existed — true even with no daemon
// anywhere — so an operator whose console showed nothing was told it was attached.
func TestConsoleStateReflectsTheSTREAMNotTheModel(t *testing.T) {
	m := newModel() // a console model exists, but nothing has connected yet
	if text := rowText(m.PaneRows()); strings.Contains(text, "streaming") {
		t.Errorf("home claims the stream is live before anything connected:\n%s", text)
	}
	if !strings.Contains(rowText(m.PaneRows()), "connecting") {
		t.Errorf("home does not say it is still connecting:\n%s", rowText(m.PaneRows()))
	}

	m.SetConsoleStream(false, "no event daemon at 127.0.0.1:8010 — start it with: make obsd")
	rows := m.PaneRows()
	text := rowText(rows)
	if strings.Contains(text, "streaming") {
		t.Errorf("home reports streaming with a failed stream:\n%s", text)
	}
	if !strings.Contains(text, "make obsd") {
		t.Errorf("home does not say how to fix it:\n%s", text)
	}
	// It is a WARNING, never an error: the admin panes work without the daemon.
	assertLevel(t, rows, "no event daemon", "WARN")
	if !strings.Contains(text, "admin panes still work") {
		t.Errorf("home reads as broken when only the daemon is missing:\n%s", text)
	}

	m.SetConsoleStream(true, "")
	if !strings.Contains(rowText(m.PaneRows()), "streaming") {
		t.Errorf("a live stream is not reported as live:\n%s", rowText(m.PaneRows()))
	}
}

// TestConsolePaneExplainsAnEmptyStream: an empty console because the daemon is unreachable must not look
// like an empty console because nothing has happened. That ambiguity is how this was reported as "the
// console isn't logging anything" with no further clue.
func TestConsolePaneExplainsAnEmptyStream(t *testing.T) {
	m := newModel()
	m.pane = PaneConsole
	m.SetConsoleStream(false, "no event daemon at 127.0.0.1:8010")
	rows := m.PaneRows()
	if len(rows) == 0 {
		t.Fatal("the console pane renders nothing with a dead stream — indistinguishable from a quiet one")
	}
	if !strings.Contains(rows[0].Text, "no event daemon") || rows[0].Level != "WARN" {
		t.Errorf("the console pane does not explain the empty stream: %+v", rows[0])
	}

	// Once events exist, the pane must get out of the way and let the console model render them.
	m.SetConsoleStream(true, "")
	m.Console().Add(obs.Event{Level: "INFO", Event: "answer.complete"})
	if rows := m.PaneRows(); rows != nil {
		t.Errorf("the console pane overrode a live console with its own rows: %+v", rows)
	}
}

// TestSetConsoleStreamIsSafeUnderRace: the stream runs on its own goroutine while the key loop reads it.
func TestSetConsoleStreamIsSafeUnderRace(t *testing.T) {
	m := newModel()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for range 50 {
				m.SetConsoleStream(i%2 == 0, "detail")
			}
		}(i)
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_ = m.PaneRows()
			}
		}()
	}
	wg.Wait()
}

// TestHeaderFitsTheNarrowestTerminal. The tab bar overflowed 80 columns and silently lost its last tab, so
// an operator on a default-width terminal could not see that a shell pane existed.
func TestHeaderFitsTheNarrowestTerminal(t *testing.T) {
	m := newModel()
	m.SetSize(80, 24)
	header := m.Header()
	if len([]rune(header)) != 80 {
		t.Errorf("header is %d runes at width 80; the bar must fill the line exactly", len([]rune(header)))
	}
	for _, pane := range panes {
		if !strings.Contains(header, pane.Title()) {
			t.Errorf("pane %q is missing from an 80-column header:\n%q", pane.Title(), header)
		}
	}
	// The footer must fill the line exactly too, or the reverse-video bar stops mid-screen.
	if len([]rune(m.Footer())) != 80 {
		t.Errorf("footer is %d runes at width 80, want exactly 80", len([]rune(m.Footer())))
	}
}

// TestTruncateCountsRunesNotBytes: splitting a multi-byte character emits a partial rune, which terminals
// render as a replacement glyph and which shifts every column after it.
func TestTruncateCountsRunesNotBytes(t *testing.T) {
	m := newModel()
	m.SetSize(10, 24)
	for _, line := range []string{"ééééééééééééé", "straight ascii line that is long", "日本語のテキストです"} {
		got := m.Truncate(line)
		if len([]rune(got)) > 10 {
			t.Errorf("Truncate(%q) = %q, %d runes — wider than the terminal", line, got, len([]rune(got)))
		}
		if !utf8.ValidString(got) {
			t.Errorf("Truncate(%q) produced invalid UTF-8: %q", line, got)
		}
	}
	// A line that fits is returned untouched, with no ellipsis.
	if got := m.Truncate("short"); got != "short" {
		t.Errorf("Truncate truncated a line that fits: %q", got)
	}
	// Degenerate widths must not panic.
	for _, width := range []int{0, 1, 2} {
		narrow := newModel()
		narrow.SetSize(width, 24)
		_ = narrow.Truncate("something long")
		_ = narrow.Header()
		_ = narrow.Footer()
	}
}

// --- sizing --------------------------------------------------------------------------------------------

// TestSetSizeReachesTheConsoleModel is the regression for the reported "ugly and cropped" frame. The console
// model defaults to 80x24 and renders its own rows against those numbers, so a shell that never set them
// cropped every event at 80 columns and drew 22 rows of log into an 88-row window.
func TestSetSizeReachesTheConsoleModel(t *testing.T) {
	m := newModel()
	m.SetSize(336, 88)
	if m.Console().Width != 336 {
		t.Errorf("console width = %d, want the terminal's 336 — this is the crop", m.Console().Width)
	}
	// The console must fill the shell's body EXACTLY: it subtracts its own header and footer, which the
	// shell draws instead, so handing it the raw body left blank rows at the bottom of every frame.
	if m.Console().BodyHeight() != m.BodyHeight() {
		t.Errorf("console body = %d, shell body = %d; the pane must fill exactly",
			m.Console().BodyHeight(), m.BodyHeight())
	}
	// The shell's body is the terminal minus its own two bars.
	if m.BodyHeight() != 88-2 {
		t.Errorf("shell body = %d, want %d", m.BodyHeight(), 88-2)
	}

	// Degenerate sizes must not produce a zero or negative body, which would panic a renderer that slices.
	// The reported size is clamped at the door rather than only at each use: a caller reading Width() to lay
	// out its own content would otherwise get a negative number and compute a negative slice bound.
	for _, size := range [][2]int{{0, 0}, {1, 1}, {-5, -5}, {200, 2}} {
		probe := newModel()
		probe.SetSize(size[0], size[1])
		if probe.Width() < 1 || probe.Height() < 1 {
			t.Errorf("SetSize(%d,%d) reports %dx%d; the size must be clamped at the door",
				size[0], size[1], probe.Width(), probe.Height())
		}
		if probe.BodyHeight() < 1 {
			t.Errorf("SetSize(%d,%d) gives body %d", size[0], size[1], probe.BodyHeight())
		}
		if probe.Console().BodyHeight() < 1 {
			t.Errorf("SetSize(%d,%d) gives console body %d", size[0], size[1], probe.Console().BodyHeight())
		}
		if probe.Console().Width < 1 {
			t.Errorf("SetSize(%d,%d) gives console width %d", size[0], size[1], probe.Console().Width)
		}
	}
	// A nil console must not panic on resize.
	New(nil).SetSize(100, 40)
}

// TestHeaderNamesTheGateway: with more than one gateway on a machine, a tab bar that does not say which is
// a fast way to change the wrong thing.
func TestHeaderNamesTheGateway(t *testing.T) {
	m := newModel()
	m.SetSize(120, 40)
	m.SetGateway("http://127.0.0.1:8000")
	header := m.Header()
	if !strings.Contains(header, "127.0.0.1:8000") {
		t.Errorf("header does not name the gateway:\n%q", header)
	}
	// The scheme is noise in a bar that has to fit; the address is the part that disambiguates.
	if strings.Contains(header, "http://") {
		t.Errorf("header carries the scheme, wasting width:\n%q", header)
	}
	if len([]rune(header)) != 120 {
		t.Errorf("header is %d runes, want exactly the terminal width", len([]rune(header)))
	}
	// With no gateway set it must still fill the line rather than leaving a ragged bar.
	bare := newModel()
	bare.SetSize(120, 40)
	if len([]rune(bare.Header())) != 120 {
		t.Errorf("header with no gateway is %d runes, want 120", len([]rune(bare.Header())))
	}
	// A narrow terminal must keep the TABS and drop the address, not the other way round.
	narrow := newModel()
	narrow.SetSize(80, 24)
	narrow.SetGateway("http://127.0.0.1:8000")
	if !strings.Contains(narrow.Header(), "home") {
		t.Errorf("a narrow header lost its tabs to the address:\n%q", narrow.Header())
	}
}
