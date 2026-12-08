// Probing a registered corpus: is the file there, is it ours, and is it the latent space we query with?
//
// BUSINESS PURPOSE: the Admin surface must be able to say whether a corpus will serve BEFORE it is made
// primary, and boot must be able to report a corpus it could not use instead of failing to start. Both
// questions are the same question, so they run through one function.
//
// IT DOES NOT LOAD THE CORPUS. rag.VerifySnapshot answers entirely in aggregate SQL — measured at 122 ms
// on the real 41 MB corpus and 133 ms on the 49 MB email corpus — so validating is cheap enough for an
// interactive click and for every row at boot. That measurement is why there is no second, lighter "just
// read meta" probe: a second opinion on "is this corpus usable" is how the Makefile gate and the loader
// drifted apart in the first place, and VerifySnapshot exists to be the only one.
//
// CRITICALITY: HIGH — this is what stands between a registry row and a corpus the gateway cannot read.
// DEPENDENCIES: pkg/rag for the shared verifier (pkg/rag imports none of this, so no cycle).
package corpus

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"patronus/pkg/rag"
)

// Reason is a closed-vocabulary token for WHY a corpus is or is not usable. Closed because it goes in the
// event stream, which admits only enum-shaped values, and because the Admin surface renders one line per
// reason — prose belongs in Detail.
type Reason string

const (
	ReasonAvailable           Reason = "available"
	ReasonOutsideRoot         Reason = "outside_root"
	ReasonMissing             Reason = "missing"
	ReasonNotAFile            Reason = "not_a_file"
	ReasonUnreadable          Reason = "unreadable"
	ReasonSchemaMismatch      Reason = "schema_mismatch"
	ReasonEmbedModelUnstamped Reason = "embed_model_unstamped"
	ReasonEmbedModelMismatch  Reason = "embed_model_mismatch"
	ReasonInvariantViolated   Reason = "invariant_violated"
)

// Status is a Ref plus everything the disk had to say about it.
type Status struct {
	Ref
	ResolvedPath   string // absolute, inside the root; "" when resolution itself failed
	Available      bool
	Reason         Reason
	Detail         string // prose for the operator; never goes in an event attribute
	EmbeddingModel string // as the SNAPSHOT records it — the registry stores no second opinion
	SchemaVersion  int
	Dim            int
	Chunks         int
	SizeBytes      int64
	Sources        map[string]rag.SourceCount
	Problems       []string
}

// Probe answers whether this corpus can serve, and says why when it cannot.
//
// expectedEmbedModel is the model the GATEWAY queries with. An unstamped snapshot is refused rather than
// assumed, for the reason the loader gives: the candidate embedders share a dimension, so a wrong guess is
// undetectable and degrades retrieval silently rather than failing.
func Probe(root string, ref Ref, expectedEmbedModel string) Status {
	status := Status{Ref: ref, Sources: map[string]rag.SourceCount{}}

	resolved, err := ResolvePath(root, ref.Path)
	if err != nil {
		status.Reason = ReasonOutsideRoot
		status.Detail = err.Error()
		return status
	}
	status.ResolvedPath = resolved

	info, err := os.Stat(resolved)
	switch {
	case errors.Is(err, os.ErrNotExist):
		status.Reason = ReasonMissing
		status.Detail = fmt.Sprintf("no file at %s — export it, or point this corpus elsewhere", resolved)
		return status
	case err != nil:
		status.Reason = ReasonUnreadable
		status.Detail = fmt.Sprintf("cannot stat %s: %v", resolved, err)
		return status
	case !info.Mode().IsRegular():
		status.Reason = ReasonNotAFile
		status.Detail = fmt.Sprintf("%s is not a regular file (mode %s)", resolved, info.Mode())
		return status
	}
	status.SizeBytes = info.Size()

	// Pass "" so the verifier does NOT judge the model: this function owns the embedding-model reason codes,
	// and recovering which of several problems fired by matching the verifier's prose would be a string
	// dependency between two packages.
	report, err := rag.VerifySnapshot(resolved, "")
	status.SchemaVersion = report.SchemaVersion
	status.Chunks = report.Chunks
	status.Dim = report.Dim
	status.EmbeddingModel = report.EmbeddingModel
	if len(report.SourceCounts) > 0 {
		status.Sources = report.SourceCounts
	}
	status.Problems = report.Problems
	if err != nil {
		// VerifySnapshot reports an unsupported schema only after it has read the version, so a non-zero
		// version on the error path means the file IS ours and the format is the disagreement.
		if report.SchemaVersion != 0 && report.SchemaVersion != rag.SnapshotSchemaVersion {
			status.Reason = ReasonSchemaMismatch
			status.Detail = fmt.Sprintf("snapshot schema_version %d, this build reads %d — re-export it",
				report.SchemaVersion, rag.SnapshotSchemaVersion)
			return status
		}
		status.Reason = ReasonUnreadable
		status.Detail = err.Error()
		return status
	}

	if expected := strings.TrimSpace(expectedEmbedModel); expected != "" {
		switch {
		case status.EmbeddingModel == "":
			status.Reason = ReasonEmbedModelUnstamped
			status.Detail = fmt.Sprintf("the snapshot records no embedding model, so it cannot be confirmed "+
				"to match %q; re-export it with --embed-model (the candidates share a dimension, so a guess "+
				"is undetectable)", expected)
			return status
		case !strings.EqualFold(status.EmbeddingModel, expected):
			status.Reason = ReasonEmbedModelMismatch
			status.Detail = fmt.Sprintf("embedded with %q but the gateway queries with %q — searching one "+
				"latent space with another's query vectors degrades retrieval silently",
				status.EmbeddingModel, expected)
			return status
		}
	}

	if len(status.Problems) > 0 {
		status.Reason = ReasonInvariantViolated
		status.Detail = strings.Join(status.Problems, "; ")
		return status
	}

	status.Available = true
	status.Reason = ReasonAvailable
	status.Detail = fmt.Sprintf("%d chunks, dim %d, embedded with %s", status.Chunks, status.Dim, status.EmbeddingModel)
	return status
}
