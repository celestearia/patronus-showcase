package gorag

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// draftBlocks is a draft email in the shape the model produces: a subject, a greeting, numbered steps as
// separate LINES inside one block, and a sign-off.
func draftBlocks() []llm.AnswerBlock {
	return []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		"Subject: Cell replacement on your bench rig",
		"",
		"Dear [Customer Name],",
		"",
		"To replace the cell on the carrier board:",
		"",
		"1. Release the retaining clip and lift the cell clear of the carrier board.",
		"2. Fit the replacement cell and seat it against the board.",
		"",
		"[Your name]",
	}, "\n")}}
}

func emailFigures() []llm.Figure {
	return []llm.Figure{
		{Label: "Figure 1", Image: "a.jpg", Caption: "the retaining clip released, cell lifted clear"},
		{Label: "Figure 2", Image: "b.jpg", Caption: "a crate label from the shipping bay"},
	}
}

func emailEmb() fakeEmb {
	// Body lines sit close together; the unrelated figure sits far from EVERY one of them, so it clears
	// neither the placement floor nor the display floor. Spreading the lines instead would put one of them
	// within a few tenths of a radian of the crate label and "unrelated" would stop meaning anything.
	return fakeEmb{vecs: map[string][]float64{
		query("1. Release the retaining clip and lift the cell clear of the carrier board."): unitVec(0.00),
		query("2. Fit the replacement cell and seat it against the board."):                  unitVec(0.40),
		query("To replace the cell on the carrier board:"):                                   unitVec(0.80),
		// Deliberately a STRONG match for the clip caption. Without the structural filter the marker lands
		// on the subject line and the card renders an image under "Subject:".
		query("Subject: Cell replacement on your bench rig"): unitVec(0.02),
		"the retaining clip released, cell lifted clear":     unitVec(0.01),
		"a crate label from the shipping bay":                unitVec(2.00),
	}}
}

// THE POINT: an email draft is ONE block, so the envelope's Block index cannot place anything inside it.
// The draft card renders [Figure N] inline, so the gateway writes the marker at the line it anchored.
func TestADraftEmailGetsItsFigureMarkersInline(t *testing.T) {
	blocks, figures := draftBlocks(), emailFigures()
	got := anchorEmailFigures(context.Background(), emailEmb(), blocks, figures)

	body := blocks[0].Text
	if !strings.Contains(body, "lift the cell clear of the carrier board. [Figure 1]") {
		t.Errorf("the marker was not written at the line it illustrates:\n%s", body)
	}
	// BRACKETED — the card matches [Figure N], not a bare label.
	if strings.Contains(body, " Figure 1\n") {
		t.Errorf("the marker is missing its brackets:\n%s", body)
	}
	// The unrelated crate label earns no marker.
	if strings.Contains(body, "[Figure 2]") {
		t.Errorf("an unrelated figure was marked into the body:\n%s", body)
	}
	// ...and is dropped rather than offered under "Also available".
	for _, f := range got {
		if f.Label == "Figure 2" {
			t.Error("an unrelated figure survived into the draft's figure list")
		}
	}
}

// Structural lines are not things a photograph illustrates, and a marker on the greeting or the sign-off
// would render an image in the middle of the salutation.
func TestADraftNeverMarksItsSubjectGreetingOrSignOff(t *testing.T) {
	blocks := draftBlocks()
	anchorEmailFigures(context.Background(), emailEmb(), blocks, emailFigures())
	for _, line := range strings.Split(blocks[0].Text, "\n") {
		trimmed := strings.TrimSpace(line)
		structural := strings.HasPrefix(trimmed, "Subject:") || strings.HasPrefix(trimmed, "Dear ") ||
			strings.HasPrefix(trimmed, "[Your name")
		if structural && strings.Contains(line, "[Figure") {
			t.Errorf("a marker landed on a structural line: %q", line)
		}
	}
}

// A figure that is RELATED but earned no line stays in the list, because the card offers it under
// "Also available" — only the unrelated ones are deleted.
func TestARelatedButUnplacedFigureSurvivesForTheStrip(t *testing.T) {
	blocks := draftBlocks()
	figures := []llm.Figure{
		{Label: "Figure 1", Image: "a.jpg", Caption: "the retaining clip released, cell lifted clear"},
		{Label: "Figure 2", Image: "b.jpg", Caption: "the carrier board from above"},
	}
	emb := emailEmb()
	// 1.10 rad from the nearest CANDIDATE line: cosine ~0.45, above FigureDisplayFloor (0.38) and below
	// FigureAnchorFloor (0.48). Related enough to keep, not close enough for any line to earn it. Measured
	// from step 2 at 0.40, because the draft has a step list and only its steps are candidates.
	emb.vecs["the carrier board from above"] = unitVec(1.50)
	got := anchorEmailFigures(context.Background(), emb, blocks, figures)
	if len(got) != 2 {
		t.Errorf("a related-but-unplaced figure was dropped: %d of 2 kept", len(got))
	}
}

// FAIL-OPEN: every way this can fail leaves the draft exactly as the model wrote it.
func TestEmailFigureAnchoringFailsOpen(t *testing.T) {
	original := draftBlocks()[0].Text
	for name, tc := range map[string]struct {
		emb     rag.Embedder
		blocks  []llm.AnswerBlock
		figures []llm.Figure
	}{
		"no embedder":    {nil, draftBlocks(), emailFigures()},
		"embedder error": {fakeEmb{err: errors.New("down")}, draftBlocks(), emailFigures()},
		"no figures":     {emailEmb(), draftBlocks(), nil},
		"empty body":     {emailEmb(), []llm.AnswerBlock{{Type: "summary", Text: "   "}}, emailFigures()},
		"no blocks":      {emailEmb(), nil, emailFigures()},
	} {
		got := anchorEmailFigures(context.Background(), tc.emb, tc.blocks, tc.figures)
		if len(got) != len(tc.figures) {
			t.Errorf("%s: figure list changed (%d -> %d)", name, len(tc.figures), len(got))
		}
		if len(tc.blocks) > 0 && tc.blocks[0].Text != "   " && tc.blocks[0].Text != original {
			t.Errorf("%s: the draft body was rewritten:\n%s", name, tc.blocks[0].Text)
		}
	}
}

// The email persona ALSO tells the model to write [Figure N] inline, so a marker can already be in the body
// when the anchorer runs. Two writers, one namespace: the card splits on every marker it finds, so a figure
// marked twice renders twice.
func TestADraftNeverCarriesTheSameFigureMarkerTwice(t *testing.T) {
	marked := "1. Release the retaining clip and lift the cell clear of the carrier board, pictured in [Figure 1]."
	blocks := []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		"Subject: Cell replacement on your bench rig",
		"",
		"Dear [Customer Name],",
		"",
		marked,
		"2. Fit the replacement cell and seat it against the board.",
		"",
		"[Your name]",
	}, "\n")}}
	emb := emailEmb()
	emb.vecs[query(marked)] = unitVec(0.00)

	got := anchorEmailFigures(context.Background(), emb, blocks, emailFigures())

	if n := strings.Count(blocks[0].Text, "[Figure 1]"); n != 1 {
		t.Errorf("Figure 1 is marked %d times, want 1 — the card renders it once per marker:\n%s", n, blocks[0].Text)
	}
	for _, f := range got {
		if n := strings.Count(blocks[0].Text, "["+f.Label+"]"); n > 1 {
			t.Errorf("%s is marked %d times, want at most 1", f.Label, n)
		}
	}
}

// The other half of the two-writer problem. A model that names a figure the anchorer then finds unrelated to
// every line would otherwise have that figure dropped from the envelope while its marker stayed in the body —
// and the card, splitting on a marker it cannot resolve, silently swallows it.
func TestADraftKeepsAFigureTheModelNamedEvenIfItAnchorsNowhere(t *testing.T) {
	named := "2. Check the crate label before you ship the old cell back, see [Figure 2]."
	blocks := []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		"Subject: Cell replacement on your bench rig",
		"",
		"Dear [Customer Name],",
		"",
		"1. Release the retaining clip and lift the cell clear of the carrier board.",
		named,
		"",
		"[Your name]",
	}, "\n")}}
	emb := emailEmb()
	// Sits in the BODY cluster, far from the crate caption at 2.00 — so Figure 2 is unrelated to every line
	// and anchors nowhere, even though the model has already named it.
	emb.vecs[query(named)] = unitVec(0.10)

	got := anchorEmailFigures(context.Background(), emb, blocks, emailFigures())

	if !strings.Contains(blocks[0].Text, "[Figure 2]") {
		t.Fatal("premise broken — the model's marker is gone, so nothing needs the figure kept")
	}
	if n := strings.Count(blocks[0].Text, "[Figure 2]"); n != 1 {
		t.Errorf("Figure 2 is marked %d times, want 1", n)
	}
	var labels []string
	for _, f := range got {
		labels = append(labels, f.Label)
	}
	if !slices.Contains(labels, "Figure 2") {
		t.Errorf("the body marks Figure 2 but the envelope dropped it, so the card has nothing to render: %v", labels)
	}
}

// The measured Vine defect. A draft that walks through steps also carries administrative prose ("An Acme
// field service engineer will carry out the cleaning work"), which shares its nouns with a caption and so
// outscores the step that shows the action. With a step list present, only steps may hold a figure.
func TestAStepListKeepsFiguresOffAdministrativeProse(t *testing.T) {
	admin := "An Acme field service engineer will carry out the cleaning work on your instrument."
	blocks := []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		"Subject: Cleaning the processing assembly",
		"",
		"Dear [Customer Name],",
		"",
		admin,
		"1. Pull the processing assembly straight out of the port to remove it.",
		"2. Inspect the assembly for defects before refitting it.",
		"",
		"[Your name]",
	}, "\n")}}
	// The caption sits nearly on top of the administrative line and 0.9 rad from step 1 — cos 0.62, still
	// well above the placement floor. Unrestricted, the administrative line wins outright.
	emb := fakeEmb{vecs: map[string][]float64{
		query(admin): unitVec(0.05),
		query("1. Pull the processing assembly straight out of the port to remove it."): unitVec(0.90),
		query("2. Inspect the assembly for defects before refitting it."):               unitVec(2.40),
		"the processing assembly withdrawn from its port":                               unitVec(0.00),
	}}
	figures := []llm.Figure{{Label: "Figure 1", Image: "a.jpg", Caption: "the processing assembly withdrawn from its port"}}

	anchorEmailFigures(context.Background(), emb, blocks, figures)

	body := blocks[0].Text
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "[Figure 1]") && !isNumberedStep(strings.TrimSpace(line)) {
			t.Errorf("Figure 1 landed on a line that is not a step, which illustrates nothing:\n  %s", line)
		}
	}
	if !strings.Contains(body, "port to remove it. [Figure 1]") {
		t.Errorf("Figure 1 did not reach the step that shows the action:\n%s", body)
	}
}

// A draft with no step list is prose, and its sentences are the only candidates there are — narrowing to
// steps would silently stop anchoring. The structural filter is then the ONLY thing keeping a figure off the
// subject line, so this is also what keeps that filter honest.
func TestAProseDraftStillAnchorsAndStillSparesItsSubject(t *testing.T) {
	subject := "Subject: Replacing the cell on the carrier board"
	body := "The cell is held to the carrier board by double-stick tape; release the retaining clip and lift it clear."
	blocks := []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		subject,
		"",
		"Dear [Customer Name],",
		"",
		body,
		"",
		"[Your name]",
	}, "\n")}}
	if n := strings.Count(blocks[0].Text, "\n1. "); n != 0 {
		t.Fatalf("premise broken — the fixture has a step list, so prose candidacy is not being exercised")
	}
	// The caption is a STRONGER match for the subject than for the body sentence; only the structural filter
	// keeps the marker off it.
	emb := fakeEmb{vecs: map[string][]float64{
		query(subject): unitVec(0.02),
		query(body):    unitVec(0.40),
		"the retaining clip released, cell lifted clear": unitVec(0.00),
	}}
	figures := []llm.Figure{{Label: "Figure 1", Image: "a.jpg", Caption: "the retaining clip released, cell lifted clear"}}

	anchorEmailFigures(context.Background(), emb, blocks, figures)

	if strings.Contains(blocks[0].Text, "board [Figure 1]") || strings.Contains(blocks[0].Text, subject+" [Figure 1]") {
		t.Errorf("the subject line was marked:\n%s", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, "lift it clear. [Figure 1]") {
		t.Errorf("a prose draft anchored nothing — narrowing to steps must not apply without a step list:\n%s", blocks[0].Text)
	}
}

// Both sides of the step-list threshold. ONE numbered line is not a step list — it is a sentence that happens
// to start with "1." — so the draft is still prose and its other sentences stay candidates. Two makes a list.
func TestOneNumberedLineIsNotAStepList(t *testing.T) {
	only := "1. Release the retaining clip and lift the cell clear of the carrier board."
	prose := "The replacement cell seats against the board under the same double-stick tape."
	build := func(lines ...string) []llm.AnswerBlock {
		return []llm.AnswerBlock{{Type: "summary", Text: strings.Join(lines, "\n")}}
	}
	emb := fakeEmb{vecs: map[string][]float64{
		query(only):  unitVec(1.40),
		query(prose): unitVec(0.00),
		query("2. Fit the replacement cell and seat it against the board."): unitVec(1.40),
		"the replacement cell seated under its tape":                        unitVec(0.00),
	}}
	figures := func() []llm.Figure {
		return []llm.Figure{{Label: "Figure 1", Image: "a.jpg", Caption: "the replacement cell seated under its tape"}}
	}

	// One numbered line: prose rules apply, so the prose sentence (the real match) can hold the figure.
	one := build("Subject: Cell replacement", "", "Dear [Customer Name],", "", only, prose, "", "[Your name]")
	anchorEmailFigures(context.Background(), emb, one, figures())
	if !strings.Contains(one[0].Text, "double-stick tape. [Figure 1]") {
		t.Errorf("one numbered line was treated as a step list, so the prose sentence lost its figure:\n%s", one[0].Text)
	}

	// Two numbered lines: a step list, so the prose sentence is no longer a candidate at all.
	two := build("Subject: Cell replacement", "", "Dear [Customer Name],", "", only,
		"2. Fit the replacement cell and seat it against the board.", prose, "", "[Your name]")
	anchorEmailFigures(context.Background(), emb, two, figures())
	if strings.Contains(two[0].Text, "double-stick tape. [Figure 1]") {
		t.Errorf("with a step list present, a non-step line still took the figure:\n%s", two[0].Text)
	}
}

// A short line carries too little signal to anchor on, and a prose draft has no step list to exclude it. The
// sign-off words are caught by emailStructuralLine; this is the stub that is not one of them.
func TestAProseDraftDoesNotAnchorToAStubLine(t *testing.T) {
	stub := "The battery is low."
	body := "Release the retaining clip and lift the cell clear of the carrier board before fitting the new one."
	blocks := []llm.AnswerBlock{{Type: "summary", Text: strings.Join([]string{
		"Subject: Cell replacement", "", "Dear [Customer Name],", "", stub, body, "", "[Your name]",
	}, "\n")}}
	if emailStructuralLine.MatchString(stub) {
		t.Fatalf("premise broken — %q is caught by the structural filter, so the length guard is untested", stub)
	}
	// The stub is the caption's BEST match; only its length keeps the figure off it.
	emb := fakeEmb{vecs: map[string][]float64{
		query(stub): unitVec(0.00),
		query(body): unitVec(0.40),
		"a flat CMOS cell lifted clear of its carrier": unitVec(0.02),
	}}
	figures := []llm.Figure{{Label: "Figure 1", Image: "a.jpg", Caption: "a flat CMOS cell lifted clear of its carrier"}}

	anchorEmailFigures(context.Background(), emb, blocks, figures)

	if strings.Contains(blocks[0].Text, stub+" [Figure 1]") {
		t.Errorf("the figure anchored to a stub line:\n%s", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, "fitting the new one. [Figure 1]") {
		t.Errorf("the figure did not reach the one line with enough text to earn it:\n%s", blocks[0].Text)
	}
}
