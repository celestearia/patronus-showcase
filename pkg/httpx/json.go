package httpx

import (
	"encoding/json"
	"net/http"
)

// WriteJSON writes one JSON response with the supplied status.
func WriteJSON(response http.ResponseWriter, status int, payload any) error {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(payload); err != nil {
		return err
	}
	return nil
}
