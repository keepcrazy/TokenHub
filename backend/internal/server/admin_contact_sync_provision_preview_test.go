package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContactSyncProvisionPreviewIsReadOnlyAndAllocatesIndependentSuffixes(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "admin-preview", Username: "preview-admin", Name: "Preview Admin", Email: "preview-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	for _, row := range []DirectoryEmployee{
		{ID: "preview-1", Source: directorySourceFeishu, ExternalID: "union-1", Name: "陈志强"},
		{ID: "preview-2", Source: directorySourceFeishu, ExternalID: "union-2", Name: "陈周琴"},
	} {
		if err := store.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision-preview", strings.NewReader(`{"external_ids":["union-1","union-2"]}`))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("preview response must not be cached")
	}
	var payload struct {
		Data []directoryProvisionPreview `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 2 || payload.Data[0].Username != "chenzhiqiang" || payload.Data[0].Email != "czq@suijin.com" || payload.Data[1].Username != "chenzhouqin" || payload.Data[1].Email != "czq1@suijin.com" {
		t.Fatalf("unexpected preview allocations: %+v", payload.Data)
	}
	var rows []DirectoryEmployee
	if err := store.db.Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Username != "" || row.Email != "" || row.AdminUserID != "" {
			t.Fatalf("preview wrote directory row %s", row.ID)
		}
	}
	if users := store.ListAdminUsers(); len(users) != 1 {
		t.Fatalf("preview created accounts: %d", len(users))
	}
}

func TestContactSyncProvisionPreviewRejectsDuplicateAndBoundEmployees(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "admin-preview", Username: "preview-admin", Name: "Preview Admin", Email: "preview-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&DirectoryEmployee{ID: "preview-bound", Source: directorySourceFeishu, ExternalID: "bound", Name: "Linked", AdminUserID: "admin-preview"}).Error; err != nil {
		t.Fatal(err)
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"external_ids":["bound","bound"]}`, http.StatusBadRequest},
		{`{"external_ids":["bound"]}`, http.StatusConflict},
		{`{"external_ids":["absent"]}`, http.StatusNotFound},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision-preview", strings.NewReader(test.body))
		request.Header.Set("Authorization", "Bearer dev_admin_token")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("preview %s status=%d body=%s", test.body, response.Code, response.Body.String())
		}
	}
}
