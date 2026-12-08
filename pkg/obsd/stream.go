package obsd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"patronus/pkg/obs"
)

// BUSINESS PURPOSE: the console, for a terminal. Connect to the daemon's port and watch events arrive.
//
//	curl -N http://127.0.0.1:8010/stream
//	curl -N 'http://127.0.0.1:8010/stream?event=answer.complete'
//
// WHY TEXT HERE IS NOT A RETURN TO TEXT-AS-TRANSPORT. Events travel and are stored as typed frames; that
// is the boundary that matters, and nothing downstream re-parses them. What happens here is RENDERING at
// the last possible moment, for a human reading a terminal. The structured form is still available on the
// same port (?format=json, and /api/observability for history), so tooling never has to scrape this.
//
// CRITICALITY: LOW. A subscriber that falls behind is dropped, never the events.
//
// DEPENDENCIES: the Store (backlog) and a fan-out of live events.

// subscriber receives events as they arrive.
type subscriber struct {
	ch    chan obs.Event
	query Query
}

// subscribe registers a live listener. The channel is BUFFERED and a full one is skipped rather than
// waited on: a terminal that stops reading must never apply backpressure all the way to the gateway.
func (d *Daemon) subscribe(q Query) (<-chan obs.Event, func()) {
	sub := &subscriber{ch: make(chan obs.Event, 256), query: q}
	d.subMu.Lock()
	if d.subs == nil {
		d.subs = make(map[*subscriber]struct{})
	}
	d.subs[sub] = struct{}{}
	d.subMu.Unlock()

	return sub.ch, func() {
		d.subMu.Lock()
		delete(d.subs, sub)
		d.subMu.Unlock()
		close(sub.ch)
	}
}

// fanout delivers one event to every matching subscriber, skipping any that is not keeping up.
func (d *Daemon) fanout(event obs.Event) {
	d.subMu.RLock()
	defer d.subMu.RUnlock()
	for sub := range d.subs {
		if !sub.query.matches(event) {
			continue
		}
		select {
		case sub.ch <- event:
		default:
			// Dropped for this subscriber only. Its terminal misses a line; the daemon, the file and
			// every other reader are unaffected.
		}
	}
}

// handleStream writes a live, human-readable tail.
func (d *Daemon) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	q := queryFrom(r)
	asJSON := r.URL.Query().Get("format") == "json"

	w.Header().Set("Content-Type", contentType(asJSON))
	// Terminals buffer nothing useful here, and a proxy that did would defeat the point.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	// Subscribe BEFORE reading the backlog, so an event arriving between the two is delivered by the
	// live path rather than falling into the gap.
	live, unsubscribe := d.subscribe(q)
	defer unsubscribe()

	// Recent history first, oldest to newest, so the terminal reads like a log rather than backwards.
	backlog := d.store.Select(Query{
		Level: q.Level, Event: q.Event, RequestID: q.RequestID, Since: q.Since,
		Limit: backlogLines(r),
	}).Events
	for i := len(backlog) - 1; i >= 0; i-- {
		fmt.Fprint(w, render(backlog[i], asJSON))
	}
	flusher.Flush()

	// A heartbeat keeps an idle connection from being reaped by an intermediary and tells the reader the
	// stream is alive rather than stalled.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-live:
			fmt.Fprint(w, render(event, asJSON))
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, comment(asJSON))
			flusher.Flush()
		}
	}
}

func contentType(asJSON bool) string {
	if asJSON {
		return "application/x-ndjson"
	}
	return "text/plain; charset=utf-8"
}

func comment(asJSON bool) string {
	if asJSON {
		return ""
	}
	return "\n"
}

// render formats one event for its destination.
func render(event obs.Event, asJSON bool) string {
	if asJSON {
		return renderJSON(event)
	}
	return renderText(event)
}

// renderText lays an event out for a human: time, level, event name, then attributes in a stable order.
//
// Ordered so a column stays a column as lines scroll past — the whole reason to read a stream in a
// terminal is that the shape is recognisable at a glance.
func renderText(event obs.Event) string {
	var sb strings.Builder
	sb.WriteString(event.Time.Local().Format("15:04:05.000"))
	sb.WriteString(fmt.Sprintf(" %-5s ", shortLevel(event.Level)))
	sb.WriteString(fmt.Sprintf("%-22s", event.Event))

	for _, key := range orderedKeys(event.Attrs) {
		sb.WriteString(" ")
		sb.WriteString(key)
		sb.WriteString("=")
		sb.WriteString(event.Attrs[key])
	}
	sb.WriteString("\n")
	return sb.String()
}

// leadKeys come first because they are what an operator scans for; everything else follows sorted, so the
// layout is stable between lines even as the attribute set varies.
var leadKeys = []string{"route", "status", "intent", "confidence", "component", "state", "err", "duration_ms"}

func orderedKeys(attrs map[string]string) []string {
	if len(attrs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(attrs))
	out := make([]string, 0, len(attrs))
	for _, key := range leadKeys {
		if _, ok := attrs[key]; ok {
			out = append(out, key)
			seen[key] = true
		}
	}
	rest := make([]string, 0, len(attrs))
	for key := range attrs {
		// request_id is long and goes last, where it does not push the readable fields off the left.
		if seen[key] || key == "request_id" {
			continue
		}
		rest = append(rest, key)
	}
	sort.Strings(rest)
	out = append(out, rest...)
	if _, ok := attrs["request_id"]; ok {
		out = append(out, "request_id")
	}
	return out
}

func shortLevel(level string) string {
	switch strings.ToUpper(level) {
	case "WARN", "WARNING":
		return "WARN"
	case "ERROR":
		return "ERR"
	case "DEBUG":
		return "DBG"
	default:
		return "INFO"
	}
}

// renderJSON emits one event as a single NDJSON line, for tooling that wants the structured form off the
// same port rather than scraping the human rendering.
func renderJSON(event obs.Event) string {
	body, err := json.Marshal(event)
	if err != nil {
		return ""
	}
	return string(body) + "\n"
}
