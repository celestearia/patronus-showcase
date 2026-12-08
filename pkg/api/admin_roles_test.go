package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"patronus/pkg/storage"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/authz"
)

// newRoleStore opens a temp-file role store. It lived in authz_middleware_test.go until that file was
// replaced by an internal test (the user now travels in the request context under an unexported key),
// so it moved here, to the other file that needs a real catalog.
func newRoleStore(t *testing.T) *storage.SQLiteChatSessionStore {
	t.Helper()
	store, err := storage.OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "roles.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func postRole(t *testing.T, h *api.AdminRolesHandler, which string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/roles/"+which, bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	switch which {
	case "create":
		h.HandleCreate(rec, req)
	case "update":
		h.HandleUpdate(rec, req)
	case "delete":
		h.HandleDelete(rec, req)
	}
	return rec
}

func TestAdminRoles_ListReturnsCatalogAndRoles(t *testing.T) {
	store := newRoleStore(t)
	h := api.NewAdminRolesHandler(store)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/roles", nil)
	rec := httptest.NewRecorder()
	h.HandleList(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp struct {
		OK          bool         `json:"ok"`
		Roles       []authz.Role `json:"roles"`
		Permissions []string     `json:"permissions"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if !resp.OK || len(resp.Roles) != 2 {
		t.Fatalf("expected ok + 2 seeded roles, got %+v", resp)
	}
	if len(resp.Permissions) != len(authz.AllPermissions) {
		t.Errorf("expected full permission catalog, got %d", len(resp.Permissions))
	}
}

func TestAdminRoles_CreateValidationMatrix(t *testing.T) {
	store := newRoleStore(t)
	h := api.NewAdminRolesHandler(store)

	// Valid custom role.
	if rec := postRole(t, h, "create", map[string]any{"name": "Field Ops", "permissions": []string{"chat.use"}}); rec.Code != http.StatusOK {
		t.Fatalf("valid create should be 200, got %d", rec.Code)
	}
	// Duplicate -> 409.
	if rec := postRole(t, h, "create", map[string]any{"name": "Field Ops", "permissions": []string{"chat.use"}}); rec.Code != http.StatusConflict {
		t.Errorf("duplicate create should be 409, got %d", rec.Code)
	}
	// Reserved built-in name -> 403.
	if rec := postRole(t, h, "create", map[string]any{"name": "Admin", "permissions": []string{}}); rec.Code != http.StatusForbidden {
		t.Errorf("reserved name should be 403, got %d", rec.Code)
	}
	// Empty name -> 400.
	if rec := postRole(t, h, "create", map[string]any{"name": "  ", "permissions": []string{}}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty name should be 400, got %d", rec.Code)
	}
	// Unknown permission -> 400.
	if rec := postRole(t, h, "create", map[string]any{"name": "Weird", "permissions": []string{"root.everything"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown permission should be 400, got %d", rec.Code)
	}
}

func TestAdminRoles_UpdateAndDeleteGuards(t *testing.T) {
	store := newRoleStore(t)
	h := api.NewAdminRolesHandler(store)

	// Built-in User cannot be updated -> 403.
	if rec := postRole(t, h, "update", map[string]any{"name": "User", "permissions": []string{"chat.use"}}); rec.Code != http.StatusForbidden {
		t.Errorf("update built-in should be 403, got %d", rec.Code)
	}
	// Missing custom role update -> 404.
	if rec := postRole(t, h, "update", map[string]any{"name": "Ghost", "permissions": []string{"chat.use"}}); rec.Code != http.StatusNotFound {
		t.Errorf("update missing should be 404, got %d", rec.Code)
	}
	// Built-in delete -> 403.
	if rec := postRole(t, h, "delete", map[string]any{"name": "Admin"}); rec.Code != http.StatusForbidden {
		t.Errorf("delete built-in should be 403, got %d", rec.Code)
	}
	// Missing delete -> 404.
	if rec := postRole(t, h, "delete", map[string]any{"name": "Ghost"}); rec.Code != http.StatusNotFound {
		t.Errorf("delete missing should be 404, got %d", rec.Code)
	}

	// Create then update then delete a real custom role end-to-end.
	postRole(t, h, "create", map[string]any{"name": "Contractor", "permissions": []string{"chat.use"}})
	if rec := postRole(t, h, "update", map[string]any{"name": "Contractor", "permissions": []string{"chat.use", "entity.disclose"}}); rec.Code != http.StatusOK {
		t.Errorf("update custom should be 200, got %d", rec.Code)
	}
	if rec := postRole(t, h, "delete", map[string]any{"name": "Contractor"}); rec.Code != http.StatusOK {
		t.Errorf("delete custom should be 200, got %d", rec.Code)
	}
}

func TestAdminRoles_FailClosedWithoutStore(t *testing.T) {
	h := api.NewAdminRolesHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/roles", nil)
	rec := httptest.NewRecorder()
	h.HandleList(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store should be 503, got %d", rec.Code)
	}
}
