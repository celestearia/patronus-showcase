package obs

import (
	"log/slog"
	"strings"
	"testing"
)

// TestKindID_CannotCarryAnEmail is the test that converts call-site discipline into an invariant.
//
// Before ADR-0017 this assertion FAILED: KindID was checked against enumShape, whose tail class admits
// "." and "@", so an email was enum-shaped and obs.ID("actor", …) wrote it straight into the audit
// stream. The actor field is the single most likely place for a well-meant "attribute it to the person"
// to put an address, which is why it gets a test rather than a comment.
func TestKindID_CannotCarryAnEmail(t *testing.T) {
	for _, value := range []string{
		"a.person@example.com",
		"ada@example.test",
		"ADA@EXAMPLE.TEST",
		"first.last+tag@sub.example.co.uk",
		"Aria Celeste",          // a display name, rejected on the space
		"usr_abc@example.test",  // an id-looking prefix does not launder the rest
		"/api/v1/admin/cleaner", // a route pattern belongs in KindEnum, not KindID
		"mxbai-embed-large:latest",
	} {
		for _, field := range []string{"actor", "session_id", "request_id"} {
			if permit(field, slog.StringValue(value)) {
				t.Errorf("%s accepted %q — an identifier field must not carry a name, an address or corpus content", field, value)
			}
		}
	}
}

// TestKindID_CannotTellACaseNumberFromAnOpaqueId records a LIMIT of this check rather than a property
// of it, because a reader who assumed otherwise would draw the wrong conclusion from the test above.
//
// A bare Salesforce case number like "00071234" is genuinely id-shaped: digits only, no punctuation.
// Excluding it would mean applying the digit-run rule to KindID, and allowlist.go records the
// measurement that says not to -- it dropped request_id from 53% of access lines, so correlation worked
// or failed depending on the random id. The digit-run rule therefore lives on KindEnum, which is the
// slot a corpus-derived value could plausibly be mislabelled into.
//
// What protects the id fields is that they are only ever written with a gateway-generated value. That is
// call-site discipline, and this test says so out loud instead of letting the shape check look stronger
// than it is.
func TestKindID_CannotTellACaseNumberFromAnOpaqueId(t *testing.T) {
	if !permit("actor", slog.StringValue("00071234")) {
		t.Skip("KindID now rejects bare digit strings; if that was deliberate, delete this test and the " +
			"paragraph in allowlist.go explaining why digit-run checking is off for ids")
	}
	// Documented, not asserted as desirable: the same value IS refused in an enum slot, which is where
	// corpus-derived content could actually arrive.
	if permit("intent", slog.StringValue("00071234")) {
		t.Error("a case number reached an enum field — the digit-run rule is what stops that, and it is off")
	}
}

// TestKindID_StillAcceptsEveryIdTheGatewayActuallyGenerates is the other half.
//
// A tightened shape that silently dropped real ids would be the same defect the digit-run comment in
// allowlist.go records: correlation that works or fails depending on the random id, which is worse than
// failing outright. The fallback shapes are included deliberately — two generators still have them.
func TestKindID_StillAcceptsEveryIdTheGatewayActuallyGenerates(t *testing.T) {
	// The real generators are NOT called here: pkg/httpx imports pkg/obs, so importing it back from a
	// test in this package is an import cycle. The literals below are transcribed from
	// httpx.NewRequestID, newChatSessionID and storage.NewUserID, including their fallback branches.
	values := []string{
		"req_0123456789abcdef0123456789abcdef",
		"req_1736000000000000000_1", // NewRequestID's counter fallback
		"session_0123456789abcdef0123456789abcdef",
		"session_fallback_1736000000000000000_1", // newChatSessionID's counter fallback
		"usr_0123456789abcdef0123456789abcdef",
		"lus_0123456789abcdef0123456789abcdef", // the retired cookie, still in old events
	}
	for _, value := range values {
		for _, field := range []string{"actor", "session_id", "request_id"} {
			if !permit(field, slog.StringValue(value)) {
				t.Errorf("%s REJECTED %q — a real gateway id must still reach the audit stream", field, value)
			}
		}
	}

	t.Run("and it is still bounded", func(t *testing.T) {
		if permit("actor", slog.StringValue("usr_"+strings.Repeat("a", 200))) {
			t.Error("an unbounded id was accepted")
		}
		if permit("actor", slog.StringValue("")) {
			t.Error("an empty id was accepted")
		}
	})
}
