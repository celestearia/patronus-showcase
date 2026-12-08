package obs

import (
	"context"
	"log/slog"
	"sync/atomic"
)

// dropped counts attributes this handler refused, process-wide. Exposed through Dropped() and surfaced on
// the admin observability endpoint: a climbing counter means a log call is silently losing a field, which
// is a bug in the CALLER, not here.
var dropped atomic.Int64

// Dropped reports how many attributes have been refused since boot.
func Dropped() int64 { return dropped.Load() }

// strict makes a drop fatal instead of silent. Tests turn it on so a rejected attribute fails the suite
// at the point of the mistake, rather than being discovered later as a missing field in a log file.
var strict atomic.Bool

// onDrop is invoked in strict mode. Package-level so the test helper can install a t.Errorf without this
// package importing testing.
var onDrop atomic.Pointer[func(key string, kind slog.Kind)]

// guard wraps a base slog.Handler and lets through only attributes permit() accepts.
//
// WHY A HANDLER AND NOT A LINT: the dangerous values are not literals a linter can see. They arrive as
// `err` (whose Error() may carry 40 characters of a figure caption — see pkg/rag/embed.go), as a path
// whose basename is a Salesforce case number, or as a %v of a struct holding retrieved text. Only a
// runtime gate sees the actual value.
type guard struct {
	base slog.Handler
}

func newGuard(base slog.Handler) *guard { return &guard{base: base} }

func (g *guard) Enabled(ctx context.Context, level slog.Level) bool {
	return g.base.Enabled(ctx, level)
}

// Handle filters the record's attributes, then forwards what survived — to the base handler (stderr, so
// `make gateway` still shows live output) AND to the sink, which carries it to the observability daemon.
//
// The attributes are filtered ONCE, here, and the resulting Event travels as itself. Nothing downstream
// re-derives structure from text, which is the whole point of the message boundary.
func (g *guard) Handle(ctx context.Context, rec slog.Record) error {
	clean := slog.NewRecord(rec.Time, rec.Level, rec.Message, rec.PC)
	event := Event{
		Time:  rec.Time,
		Level: rec.Level.String(),
		Event: rec.Message,
		Attrs: make(map[string]string, rec.NumAttrs()),
	}
	rec.Attrs(func(a slog.Attr) bool {
		if kept, ok := filter(a); ok {
			clean.AddAttrs(kept)
			event.Attrs[kept.Key] = kept.Value.String()
		}
		return true
	})
	activeSink.send(event)
	return g.base.Handle(ctx, clean)
}

// WithAttrs filters at ATTACHMENT time. This is the subtle one: slog binds With() attributes into the
// handler itself, so they never reach Handle — a guard that filtered only Handle would leave a hole
// exactly the width of the most convenient API.
func (g *guard) WithAttrs(attrs []slog.Attr) slog.Handler {
	kept := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		if k, ok := filter(a); ok {
			kept = append(kept, k)
		}
	}
	return &guard{base: g.base.WithAttrs(kept)}
}

// WithGroup is passed through. Grouping changes only how keys are RENDERED, and filter() already decided
// what may exist at all.
func (g *guard) WithGroup(name string) slog.Handler {
	if name == "" {
		return g
	}
	return &guard{base: g.base.WithGroup(name)}
}

// filter decides one attribute, returning the value to emit.
//
// RESOLVE FIRST. slog.LogValuer defers value production, so an unresolved value tells us nothing about
// what will actually be printed — a LogValuer whose LogValue() returns the user's question would pass a
// kind check performed before resolution. Resolve() collapses it to the real value, and only then is it
// judged. This is the single most important line in the package.
func filter(a slog.Attr) (slog.Attr, bool) {
	v := a.Value.Resolve()

	// A group is a container, not a value: recurse so a nested prose attribute cannot ride inside one.
	if v.Kind() == slog.KindGroup {
		inner := v.Group()
		kept := make([]slog.Attr, 0, len(inner))
		for _, sub := range inner {
			if k, ok := filter(sub); ok {
				kept = append(kept, k)
			}
		}
		if len(kept) == 0 {
			return slog.Attr{}, false
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(kept...)}, true
	}

	// Durations are normalised to whole milliseconds under the declared key, so every timing in the file
	// is one unit and one grep.
	if v.Kind() == slog.KindDuration && permit(a.Key, v) {
		return slog.Int64(a.Key, v.Duration().Milliseconds()), true
	}

	if permit(a.Key, v) {
		return slog.Attr{Key: a.Key, Value: v}, true
	}

	reject(a.Key, v.Kind())
	return slog.Attr{}, false
}

// reject records a refusal. It deliberately does NOT carry the offending value anywhere — echoing it into
// a diagnostic would leak precisely what was just refused, which is the failure mode this package exists
// to prevent. The KEY is safe: it is a developer-authored constant.
func reject(key string, kind slog.Kind) {
	dropped.Add(1)
	if strict.Load() {
		if fn := onDrop.Load(); fn != nil {
			(*fn)(key, kind)
		}
	}
}
