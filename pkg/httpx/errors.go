package httpx

import "net/http"

// ErrorDetail is the sanitized error object returned by the gateway.
type ErrorDetail struct {
	Code           string `json:"code"`
	Message        string `json:"message"`
	DataChanged    bool   `json:"data_changed"`
	SafeNextAction string `json:"safe_next_action"`
}

// ErrorEnvelope is the shared gateway error response shape.
type ErrorEnvelope struct {
	RequestID string      `json:"request_id"`
	Error     ErrorDetail `json:"error"`
}

// WriteError writes a sanitized gateway error response.
func WriteError(response http.ResponseWriter, request *http.Request, status int, detail ErrorDetail) error {
	return WriteJSON(response, status, ErrorEnvelope{
		RequestID: RequestID(request),
		Error:     detail,
	})
}

// NotFound returns the default route-miss error envelope.
func NotFound() ErrorDetail {
	return ErrorDetail{
		Code:           "not_found",
		Message:        "Route not found.",
		DataChanged:    false,
		SafeNextAction: "Check the endpoint path.",
	}
}
