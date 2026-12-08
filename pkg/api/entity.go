package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"patronus/pkg/httpx"
	"patronus/pkg/llm"
)

const maxEntityBodyBytes = 8 * 1024 // untrusted browser POST cap (review: bound request sizes)

// EntityDiscloseRequest is the browser-facing disclosure request.
type EntityDiscloseRequest struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
}

// validEntityRequest enforces the typed contract before anything reaches the worker, and IS the whitelist
// of entity kinds the disclosure endpoint serves: cases, cited documents, and cited emails (the escalation
// corpus). Anything else falls to the default and is refused. For a case,
// the ref must be digits-only and bounded — which also keeps a non-numeric ref from ever reaching
// the worker's LanceDB filter.
func validEntityRequest(payload EntityDiscloseRequest) bool {
	switch payload.Type {
	case "case":
		return validCaseRef(payload.Ref)
	case "document":
		return validDocumentRef(payload.Ref)
	case "email":
		return validEmailRef(payload.Ref)
	default:
		return false
	}
}

// validEmailRef: an email ref is a doc_id slug OR a chunk ref ("doc:ost-32#2") — the document charset plus the
// "#" chunk separator, so a citation that points at the matched message (not the thread) still validates.
func validEmailRef(ref string) bool {
	if len(ref) < 1 || len(ref) > 160 {
		return false
	}
	for _, char := range ref {
		safe := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == ':' || char == '-' || char == '_' ||
			char == '.' || char == ' ' || char == '#'
		if !safe {
			return false
		}
	}
	return true
}

// validCaseRef: a case number is digits-only and bounded, keeping a non-numeric ref out of the worker's
// LanceDB filter.
func validCaseRef(ref string) bool {
	if len(ref) < 4 || len(ref) > 12 {
		return false
	}
	for _, digit := range ref {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// validDocumentRef: a document ref is the doc_id (e.g. "doc:sw3-upgrade-instructions") — a bounded slug of
// safe characters only, so nothing that could break the worker's LanceDB filter (quotes, backslashes) ever
// reaches it.
func validDocumentRef(ref string) bool {
	if len(ref) < 1 || len(ref) > 160 {
		return false
	}
	for _, char := range ref {
		safe := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == ':' || char == '-' || char == '_' ||
			char == '.' || char == ' '
		if !safe {
			return false
		}
	}
	return true
}

// DiscloseEntity handles POST /api/entity: the right-panel disclosure for a clicked entity. It
// bounds + strictly decodes the request, validates the typed contract, and fails closed — a missing
// entity is a sanitized 404 and any worker failure a 503, never a fabricated panel.
func DiscloseEntity(discloser llm.EntityDiscloser) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		request.Body = http.MaxBytesReader(response, request.Body, maxEntityBodyBytes)
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		var payload EntityDiscloseRequest
		if err := decoder.Decode(&payload); err != nil || !validEntityRequest(payload) {
			_ = httpx.WriteError(response, request, http.StatusBadRequest, httpx.ErrorDetail{
				Code:           "invalid_entity_request",
				Message:        "That item can't be opened.",
				DataChanged:    false,
				SafeNextAction: "Try a different case reference.",
			})
			return
		}

		data, err := discloser.DiscloseEntity(request.Context(), payload.Type, payload.Ref)
		if errors.Is(err, llm.ErrEntityNotFound) {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.ErrorDetail{
				Code:           "entity_not_found",
				Message:        "No details are available for that item.",
				DataChanged:    false,
				SafeNextAction: "It may not be in the local corpus yet.",
			})
			return
		}
		if err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code:           "disclosure_unavailable",
				Message:        "The details service is unavailable.",
				DataChanged:    false,
				SafeNextAction: "Check that the RAG worker is running and try again.",
			})
			return
		}
		_ = httpx.WriteJSON(response, http.StatusOK, data)
	}
}

// UnavailableEntityDiscloser fails closed when no worker is configured (e.g. injected test runtimes).
type UnavailableEntityDiscloser struct{}

// DiscloseEntity always errors so the handler returns a sanitized 503.
func (UnavailableEntityDiscloser) DiscloseEntity(context.Context, string, string) (llm.DisclosureData, error) {
	return llm.DisclosureData{}, errors.New("entity disclosure unavailable")
}
