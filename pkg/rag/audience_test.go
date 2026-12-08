package rag

import (
	"strings"
	"sync"
	"testing"
)

// CheckAnswerAdvisories is the code backstop beneath the audience and commitment persona rules. A prompt
// rule alone is what failed twice this week: the "Alternatively," fix shipped, its unit test passed, and a
// live answer after a gateway restart was byte-identical to the one before. This catches the two families
// that actually reached an engineer.
//
// It FLAGS and never edits: the answer still reaches the FSE, carrying a note and reduced confidence.
// Regex over model prose is imprecise by nature, so a false positive must cost only a note — the same
// posture ScrubOutput already documents.

// The exact sentences from the incident. If these ever stop firing, the backstop is decorative.
func TestCheckAnswerAdvisories_CatchesTheRealFailures(t *testing.T) {
	cases := []struct {
		name, text, want string
	}{
		{"the repair commitment", "Alternatively, Acme will schedule a repair or maintenance visit.", "commitment"},
		{"we-will form", "We will arrange an onsite visit to replace the board.", "commitment"},
		{"contraction", "We'll send an engineer out next week.", "commitment"},
		{"warranty entitlement", "This replacement will be covered under your warranty.", "commitment"},
		{"dispatch", "An engineer will be dispatched to site.", "commitment"},
		{"relayed instruction", "Ask the customer to open the instrument and replace the CMOS battery.", "customer"},
		{"customer should", "The customer should remove the CPU fan plate and unplug the battery.", "customer"},
		{"have the customer", "Have the customer disconnect the mains lead and open the rear panel.", "customer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckAnswerAdvisories(tc.text, false)
			if len(got) == 0 {
				t.Fatalf("no advisory for %q", tc.text)
			}
			if !strings.Contains(strings.ToLower(strings.Join(got, " ")), tc.want) {
				t.Errorf("advisory %q does not name the %s family", got, tc.want)
			}
		})
	}
}

// The negatives matter more than the positives: an advisory on every answer that merely MENTIONS a
// customer would be noise, and noise gets ignored — which is how the original defect survived.
func TestCheckAnswerAdvisories_StaysQuietOnLegitimateText(t *testing.T) {
	quiet := []string{
		// The engineer's own framing of the fault. This is the prompt that started the incident.
		"A customer complained about an instrument not booting up. The power switch light is on.",
		"The customer reported that the screen stays black after power-on.",
		"The customer's instrument is an Arbor Aspen, serial 623.",
		// A grounded quote that service CAN be arranged is not a commitment that it WILL be.
		"Onsite service can be scheduled through the account manager (Arbor Aspen Operating Manual).",
		"Preventive maintenance is scheduled annually per the service agreement.",
		// The correct, engineer-directed form of the very procedure that went wrong.
		"Replace the logic board's coin cell. 1. Disconnect the mains lead. 2. Remove the shroud.",
		"Check the CMOS battery on the SBC — a dead cell gives power-on with no video.",
		"",
	}
	for _, text := range quiet {
		if got := CheckAnswerAdvisories(text, false); len(got) != 0 {
			t.Errorf("false positive on %q: %v", text, got)
		}
	}
}

// Degenerate input must not panic — a guardrail that crashes the answer path is worse than none.
func TestCheckAnswerAdvisories_Degenerate(t *testing.T) {
	for _, text := range []string{"", "   ", "\n\n\t", strings.Repeat("Acme ", 5000), "Acme will", "🙂"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panicked on %q: %v", text[:min(len(text), 40)], r)
				}
			}()
			CheckAnswerAdvisories(text, false)
			CheckAnswerAdvisories(text, true)
		}()
	}
}

// The gateway calls this from concurrent request handlers, so the compiled patterns must be shared and
// the function pure. Run under -race.
func TestCheckAnswerAdvisories_Concurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				if got := CheckAnswerAdvisories("Acme will schedule a repair.", false); len(got) == 0 {
					t.Error("missed a commitment under concurrency")
				}
				return
			}
			if got := CheckAnswerAdvisories("The customer reported a black screen.", true); len(got) != 0 {
				t.Errorf("false positive under concurrency: %v", got)
			}
		}(i)
	}
	wg.Wait()
}

// ── The customer-facing half ─────────────────────────────────────────────────────────────────────────
//
// THE REPORTED DEFECT: customer email drafts were still going out carrying employee-only procedures. The
// two rules above could not see it. They look for a draft that RELAYS work ("ask the customer to open…"),
// and an email has no such phrase — it addresses the customer as "you", or simply numbers the steps, and
// both rules stayed silent while the service procedure went out verbatim.
//
// The same text is judged BOTH ways in each case below, because that is the whole point: these lines are
// correct answers to the engineer and breaches to the customer, and a check that cannot tell them apart is
// either useless or unusable.
func TestCheckAnswerAdvisories_CatchesAnInternalProcedureInACustomerDraft(t *testing.T) {
	leaks := map[string]string{
		"numbered disassembly": "Dear Dr Hale,\n\nThe fault is the logic board's coin cell.\n\n1. Disconnect " +
			"the mains lead.\n2. Remove the rear panel.\n3. Replace the CMOS battery on the SBC.\n\nRegards,",
		"second-person prose": "You will need to remove the rear panel and reseat the board before the " +
			"instrument will start.",
		"please form":    "Please unplug the cable from the PCB and check continuity with a multimeter.",
		"service menu":   "You can enter service mode from the home screen and run the calibration menu.",
		"engineer mode":  "1. Open engineer mode on the touchscreen.\n2. Select the calibration menu.",
		"tool in a step": "2. Loosen the four chassis screws with a screwdriver.",
		"make sure to":   "Make sure to disconnect the cable from the manifold before refitting the cover.",
		// A leak hidden behind a legitimate first clause. Power-cycling IS the customer's to do, so the
		// phrase is excused — but excusing the whole LINE would wave the rest of it through, which is what
		// an early version of this check did.
		"power cycle then teardown": "1. Power cycle the instrument, then remove the rear panel and " +
			"reseat the board.",
		// The politest shape, and the one a careful model actually writes.
		"inverted question": "Could you open the rear panel and check whether the fan is spinning?",
	}
	for name, text := range leaks {
		t.Run(name, func(t *testing.T) {
			got := CheckAnswerAdvisories(text, true)
			if len(got) == 0 {
				t.Fatalf("no advisory on a customer-facing draft carrying a service procedure: %q", text)
			}
			if !strings.Contains(strings.ToLower(strings.Join(got, " ")), "internal procedure") {
				t.Errorf("advisory %q does not name the leak", got)
			}
			// The SAME text is the correct answer when the reader is the engineer. If it fires there too,
			// the check is unusable on the procedural path, which is most of what Patronus answers.
			for _, a := range CheckAnswerAdvisories(text, false) {
				if strings.Contains(strings.ToLower(a), "internal procedure") {
					t.Errorf("fired on an ENGINEER-facing answer, where these steps are the correct answer: %q", a)
				}
			}
		})
	}
}

// The negatives decide whether the advisory gets read or ignored. A customer draft is allowed to describe
// the fault, to name the engineer's visit, and to guide the customer through what is genuinely theirs to do
// — their own software, their own consumables, a power cycle.
func TestCheckAnswerAdvisories_LeavesALegitimateCustomerDraftAlone(t *testing.T) {
	quiet := map[string]string{
		"the shape the rule asks for": "Dear Dr Hale,\n\nThe symptoms point to the instrument's internal " +
			"clock battery losing charge. Putting it right means replacing that cell, which is internal work, " +
			"so an Acme field service engineer may need to attend.\n\nRegards,",
		"power cycle":     "1. Please power cycle the instrument and try the run again.",
		"restart":         "You can restart the instrument from the home screen before the next run.",
		"software how-to": "1. Open the Arbor software.\n2. Select Reports.\n3. Export the run log and attach it.",
		"consumable":      "1. Remove the used Processing Assembly and fit a fresh one.",
		"touchscreen":     "You can tap Settings on the home screen to confirm the software version.",
		"attach a file":   "Please reply to this email with the run report attached.",
		"describing":      "The error indicates the high-voltage supply did not reach its set point.",
		"no instruction":  "The rear panel carries the serial number, which I already have on file.",
		// Asking the customer to LOOK at, photograph or report on an internal part is not asking them to
		// work on it. A check keyed on the part alone, without the action, flags these — and a draft that
		// cannot ask for a photo of the serial label is a draft nobody will use.
		"photo request":  "Please send me a photo of the rear panel so I can read the serial.",
		"report back":    "Please let me know whether the fan is noisy when the run starts.",
		"question":       "Can you confirm whether the mains lead is the original one supplied?",
		"engineer scope": "An engineer may need to attend to replace the internal battery.",
	}
	for name, text := range quiet {
		t.Run(name, func(t *testing.T) {
			for _, a := range CheckAnswerAdvisories(text, true) {
				if strings.Contains(strings.ToLower(a), "internal procedure") {
					t.Errorf("false positive on a legitimate customer draft: %q", a)
				}
			}
		})
	}
}

// Drift guard: CustomerFacingStyle decides which drafts get the check, and the personas decide which drafts
// address a customer. They are written in different places, so pin them to each other — a third customer
// persona added without wiring the style here would silently lose the backstop, which is exactly how the
// first version of this leak survived.
func TestCustomerFacingStyleMatchesThePersonasThatAddressACustomer(t *testing.T) {
	for _, style := range []string{"", "procedural", "document_qa", "case_query", "email_readout",
		"prose_generation", "email_draft", "nonsense_style"} {
		_, persona := systemForStyle(style)
		addressesCustomer := strings.Contains(persona, "you are writing TO A CUSTOMER")
		if got := CustomerFacingStyle(style); got != addressesCustomer {
			t.Errorf("style %q: CustomerFacingStyle=%v but its persona addresses a customer=%v",
				style, got, addressesCustomer)
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
