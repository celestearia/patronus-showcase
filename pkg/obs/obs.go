package obs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Options configure the gateway's logging.
//
// The file is GONE from this side on purpose. Events now travel to the observability daemon as typed
// messages (see sink.go); the daemon owns the durable file, and the gateway keeps only stderr so
// `make gateway` still shows live output. When the daemon is unreachable the sink appends frames to the
// fallback path directly, which is durability without making the gateway a log manager again.
type Options struct {
	// Level is the minimum severity emitted. Zero value (LevelInfo) is the default.
	Level slog.Level
	// Sink carries events to the observability daemon, with a file fallback.
	Sink SinkOptions
}

var logger = slog.New(newGuard(slog.NewTextHandler(os.Stderr, nil)))

// Init installs the process logger and starts the event sink.
//
// FAIL-OPEN BY CONTRACT: nothing here can prevent the gateway from starting. An unreachable daemon is
// not an error at boot — the sink dials lazily on the first event and falls back to the file.
func Init(opts Options) {
	logger = slog.New(newGuard(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: opts.Level})))
	StartSink(opts.Sink)
}

// Logger returns the process logger. Prefer the ctx-aware helpers below, which attach correlation.
func Logger() *slog.Logger { return logger }

// --- context correlation ---------------------------------------------------------------------------

type ctxKey struct{}

// WithRequestID returns a context carrying the id, so every line emitted downstream joins to its request.
// pkg/httpx owns generating the id; this package only propagates it.
func WithRequestID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, id)
}

// RequestIDFrom returns the correlation id, or "" when unset.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

func emit(ctx context.Context, level slog.Level, msg string, attrs ...slog.Attr) {
	if !logger.Enabled(ctx, level) {
		return
	}
	if id := RequestIDFrom(ctx); id != "" {
		attrs = append(attrs, slog.String("request_id", id))
	}
	logger.LogAttrs(ctx, level, msg, attrs...)
}

// Info, Warn and Error emit one event. `msg` is a dotted event name from the code ("answer.complete"),
// never interpolated text — the whole point is that content lives in typed attributes that can be judged.
func Info(ctx context.Context, msg string, attrs ...slog.Attr) {
	emit(ctx, slog.LevelInfo, msg, attrs...)
}

func Warn(ctx context.Context, msg string, attrs ...slog.Attr) {
	emit(ctx, slog.LevelWarn, msg, attrs...)
}

func Error(ctx context.Context, msg string, attrs ...slog.Attr) {
	emit(ctx, slog.LevelError, msg, attrs...)
}

// --- typed attribute helpers -----------------------------------------------------------------------
//
// These are the ergonomic path, not the security boundary: the guard judges every attribute regardless of
// how it was built. Their value is that the obvious way to write a log line is also the safe one.

// Count is an integer quantity.
func Count(key string, n int) slog.Attr { return slog.Int64(key, int64(n)) }

// Flag is a boolean.
func Flag(key string, b bool) slog.Attr { return slog.Bool(key, b) }

// Score is a bounded float (a grounding or similarity score).
func Score(key string, f float64) slog.Attr { return slog.Float64(key, f) }

// Dur is a duration; the guard renders it as whole milliseconds.
func Dur(key string, d time.Duration) slog.Attr { return slog.Duration(key, d) }

// Enum is a token from a closed vocabulary. The guard shape-checks it, so passing prose here fails
// rather than leaking — the check is what makes "closed vocabulary" a fact instead of an intention.
func Enum(key, token string) slog.Attr { return slog.String(key, token) }

// ID is an opaque generated identifier.
func ID(key, id string) slog.Attr { return slog.String(key, id) }

// --- sanitisers for values that are unsafe by nature -------------------------------------------------

// Err reduces an error to a stable CODE, never its message.
//
// THIS IS THE ONE THAT MATTERS. pkg/rag/embed.go builds errors containing truncate(text, 40) — forty
// characters of whatever was being embedded, which on the figure path is an Acme caption and on the
// retrieval path is the engineer's question. Any log line doing err=%v published that. Emitting a code
// keeps the diagnostic ("the embedder rejected a vector") and discards the payload.
//
// Registered sentinels win; otherwise the concrete TYPE name is used, which is developer-authored and
// carries no runtime data. A wrapped *fs.PathError reports "pathError", not the path.
func Err(err error) slog.Attr {
	if err == nil {
		return slog.String("err", "none")
	}
	sentinelMu.RLock()
	for sentinel, code := range sentinels {
		if errors.Is(err, sentinel) {
			sentinelMu.RUnlock()
			return slog.String("err", code)
		}
	}
	sentinelMu.RUnlock()
	return slog.String("err", typeCode(err))
}

// sentinels maps well-known errors to short codes. Registered via RegisterError at init time by packages
// that own the sentinel, so obs does not import them (and cannot create a cycle).
var (
	sentinelMu sync.RWMutex
	sentinels  = map[error]string{
		context.Canceled:         "canceled",
		context.DeadlineExceeded: "timeout",
		io.EOF:                   "eof",
		os.ErrNotExist:           "not_found",
		os.ErrPermission:         "permission",
	}
)

// RegisterError adds a sentinel → code mapping. Call from an init() in the package that owns the error.
// Codes must be enum-shaped; a rejected code would make the attribute vanish.
func RegisterError(sentinel error, code string) {
	if sentinel == nil || !enumShape.MatchString(code) {
		return
	}
	sentinelMu.Lock()
	sentinels[sentinel] = code
	sentinelMu.Unlock()
}

// typeCode derives a short, lowercase-initial code from an error's concrete type. Type names come from
// source, never from data, which is what makes this safe where err.Error() is not.
func typeCode(err error) string {
	t := reflect.TypeOf(err)
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	name := "error"
	if t != nil && t.Name() != "" {
		name = t.Name()
	}
	name = strings.ToLower(name[:1]) + name[1:]
	if !enumShape.MatchString(name) {
		return "error"
	}
	return name
}

// Path reduces a filesystem path to a hashed basename plus its extension.
//
// pkg/api/admin_cleaner.go logs paths today, and the cleaner processes Salesforce case files whose
// FILENAMES embed case numbers — so the basename is the identifying part, not the directory. The digest
// is stable, so the same file correlates across lines; the extension survives because "the .mhtml write
// failed" is the diagnostic and the extension carries no identity.
func Path(p string) slog.Attr {
	if p == "" {
		return slog.String("path", "#00000000")
	}
	ext := strings.TrimPrefix(filepath.Ext(p), ".")
	digest := shortHash(filepath.Base(p))
	if ext == "" {
		return slog.String("path", digest)
	}
	return slog.String("path", digest+"."+ext)
}

// DocID reduces a corpus document id to source-type plus digest.
//
// A doc id is "sfcase:00071234" — the suffix is a live Salesforce CASE NUMBER. The source type is the
// half worth keeping (it answers "did this come from a case or a manual?"); the number is the half that
// must not be written down.
func DocID(id string) slog.Attr {
	if id == "" {
		return slog.String("doc_id", "#00000000")
	}
	source, rest, found := strings.Cut(id, ":")
	if !found {
		return slog.String("doc_id", shortHash(id))
	}
	source = strings.ToLower(source)
	if !enumShape.MatchString(source) {
		return slog.String("doc_id", shortHash(id))
	}
	return slog.String("doc_id", source+":"+shortHash(rest))
}

// shortHash produces "#" plus 8 hex characters — enough to correlate within one log file, too few to
// attack offline, and short enough to read. The "#" marks the value as hashed BY THIS PACKAGE, which is
// what lets digestShape reject a hand-written case number that would otherwise look identical.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "#" + hex.EncodeToString(sum[:4])
}

// --- test support ------------------------------------------------------------------------------------

// SetStrict makes every dropped attribute call fn instead of vanishing. Tests install a t.Errorf so a
// rejected field fails at the mistake rather than being found later as a hole in a log file.
func SetStrict(fn func(key string, kind slog.Kind)) {
	if fn == nil {
		strict.Store(false)
		onDrop.Store(nil)
		return
	}
	onDrop.Store(&fn)
	strict.Store(true)
}

// SetOutput redirects the process logger, for tests that inspect what was emitted.
func SetOutput(w io.Writer) {
	logger = slog.New(newGuard(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})))
}
