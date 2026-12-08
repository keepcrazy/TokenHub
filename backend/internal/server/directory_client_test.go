package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFeishuClientFetchSnapshotPaginatesAndDeduplicates(t *testing.T) {
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			tokenCalls.Add(1)
			if r.Method != http.MethodPost {
				t.Errorf("token method = %s", r.Method)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["app_id"] != "app" || body["app_secret"] != "secret" {
				t.Errorf("token request body = %#v, err=%v", body, err)
			}
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"test-token","expire":7200}`))
		case "/open-apis/contact/v3/departments/0/children":
			if r.URL.Query().Get("department_id_type") != "department_id" || r.URL.Query().Get("page_size") != "50" {
				t.Errorf("department query = %v", r.URL.Query())
			}
			if r.URL.Query().Get("page_token") == "next" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"department_id":"dep-b","name":"B"}],"has_more":false}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"department_id":"dep-a","name":"A"}],"has_more":true,"page_token":"next"}}`))
			}
		case "/open-apis/contact/v3/departments/dep-a/children", "/open-apis/contact/v3/departments/dep-b/children":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
		case "/open-apis/contact/v3/users/find_by_department":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("department_id_type") != "department_id" || r.URL.Query().Get("user_id_type") != "open_id" {
				t.Errorf("user query = %v", r.URL.Query())
			}
			switch r.URL.Query().Get("department_id") {
			case "dep-a":
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"open_id":"open-1","union_id":"union-1","name":"Employee"}],"has_more":false}}`))
			case "dep-b":
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"open_id":"open-1","union_id":"union-1","name":"Employee"}],"has_more":false}}`))
			default:
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
			}
		default:
			t.Errorf("unexpected request %s", r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL + "/open-apis"
	client.http = server.Client()
	snapshot := client.fetchSnapshot(context.Background())
	if snapshot.FailedDepartments != 0 {
		t.Fatalf("failed departments = %d", snapshot.FailedDepartments)
	}
	if len(snapshot.Departments) != 3 || snapshot.Departments["0"].Name != "(root)" {
		t.Fatalf("departments = %#v", snapshot.Departments)
	}
	if snapshot.Departments["dep-a"].ParentID != "0" || snapshot.Departments["dep-b"].ParentID != "0" {
		t.Fatalf("department parents = %#v", snapshot.Departments)
	}
	if len(snapshot.Employees) != 1 {
		t.Fatalf("employees = %#v", snapshot.Employees)
	}
	employee := snapshot.Employees["union-1"]
	if employee.User.OpenID != "open-1" || len(employee.DepartmentIDs) != 2 || employee.DepartmentIDs[0] != "dep-a" || employee.DepartmentIDs[1] != "dep-b" {
		t.Fatalf("employee snapshot = %+v", employee)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token calls = %d, want cached single call", tokenCalls.Load())
	}
}

func TestFeishuClientIsolatesDepartmentFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
		case "/contact/v3/departments/0/children":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"department_id":"bad"},{"department_id":"good"}],"has_more":false}}`))
		case "/contact/v3/departments/bad/children":
			http.Error(w, "failed", http.StatusBadRequest)
		case "/contact/v3/departments/good/children":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
		case "/contact/v3/users/find_by_department":
			if r.URL.Query().Get("department_id") == "good" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"open_id":"open","union_id":"union","name":"Employee"}],"has_more":false}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	snapshot := client.fetchSnapshot(context.Background())
	if snapshot.FailedDepartments != 1 {
		t.Fatalf("failed departments = %d, want 1", snapshot.FailedDepartments)
	}
	if len(snapshot.Employees) != 1 || snapshot.Employees["union"].User.Name != "Employee" {
		t.Fatalf("successful department data was lost: %#v", snapshot.Employees)
	}
}

func TestFeishuClientRetries429AndServerErrors(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
			return
		}
		if requests.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
	}))
	defer server.Close()
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	users, err := client.listUsers(context.Background(), "dept")
	if err != nil || len(users) != 0 {
		t.Fatalf("list users: count=%d err=%v", len(users), err)
	}
	if requests.Load() != 3 {
		t.Fatalf("requests = %d, want 3 including two retries", requests.Load())
	}
}

func TestFeishuClientRetriesAtMostThreeTimes(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
			return
		}
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	if _, err := client.listUsers(context.Background(), "dept"); err == nil {
		t.Fatal("persistent service error was ignored")
	}
	if requests.Load() != feishuMaxRetries+1 {
		t.Fatalf("requests = %d, want %d", requests.Load(), feishuMaxRetries+1)
	}
}

func TestFeishuClientConcurrencyIsBounded(t *testing.T) {
	var current, maximum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
			return
		}
		active := current.Add(1)
		for old := maximum.Load(); active > old && !maximum.CompareAndSwap(old, active); old = maximum.Load() {
		}
		time.Sleep(2 * time.Millisecond)
		current.Add(-1)
		switch {
		case r.URL.Path == "/contact/v3/departments/0/children":
			items := make([]map[string]string, 12)
			for i := range items {
				items[i] = map[string]string{"department_id": fmt.Sprintf("d%d", i)}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items, "has_more": false}})
		case strings.Contains(r.URL.Path, "/departments/"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
		}
	}))
	defer server.Close()
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	snapshot := client.fetchSnapshot(context.Background())
	if snapshot.FailedDepartments != 0 {
		t.Fatalf("failed departments = %d", snapshot.FailedDepartments)
	}
	if maximum.Load() > feishuMaxConcurrency || maximum.Load() < 2 {
		t.Fatalf("max in-flight requests = %d, want 2..%d", maximum.Load(), feishuMaxConcurrency)
	}
}

func TestFeishuClientRefreshesExpiredToken(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":600}`))
		calls.Add(1)
	}))
	defer server.Close()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	client.now = func() time.Time { return now }
	for range 2 {
		if _, err := client.tenantAccessToken(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("initial token calls = %d, want 1", calls.Load())
	}
	now = now.Add(301 * time.Second)
	if _, err := client.tenantAccessToken(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("refreshed token calls = %d, want 2", calls.Load())
	}
}

func TestWaitFeishuRetryHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitFeishuRetry(ctx, 0); err == nil {
		t.Fatal("retry wait ignored canceled context")
	}
}

func TestFeishuStatusRetriesOnly429AndServerErrors(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusTooManyRequests:    true,
		http.StatusServiceUnavailable: true,
		http.StatusBadRequest:         false,
		http.StatusUnauthorized:       false,
	} {
		if got := retryableFeishuStatus(status); got != want {
			t.Errorf("retryableFeishuStatus(%d) = %t, want %t", status, got, want)
		}
	}
}

func TestFeishuClientRejectsMalformedSuccessPages(t *testing.T) {
	for _, body := range []string{
		`{"code":0,"data":{}}`,
		`{"code":0,"data":{"has_more":false}}`,
		`{"code":0,"data":{"items":[]}}`,
		`{"code":0,"data":{"items":null,"has_more":false}}`,
		`{"code":0,"data":{"items":{},"has_more":false}}`,
		`{"code":0,"data":{"items":[],"has_more":null}}`,
		`{"code":0,"data":{"items":[],"has_more":"false"}}`,
		`{"data":{"items":[],"has_more":false}}`,
		`{"code":null,"data":{"items":[],"has_more":false}}`,
		`{"code":"0","data":{"items":[],"has_more":false}}`,
	} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer server.Close()
			client := newFeishuClient("app", "secret")
			client.baseURL = server.URL
			client.http = server.Client()
			client.token = "cached"
			client.tokenExpires = time.Now().Add(time.Hour)
			if _, err := client.listUsers(context.Background(), "dept"); err == nil {
				t.Fatal("malformed user page accepted")
			}
			if _, err := client.listDepartments(context.Background(), "dept"); err == nil {
				t.Fatal("malformed department page accepted")
			}
			snapshot := client.fetchSnapshot(context.Background())
			if snapshot.FailedDepartments == 0 || snapshot.Error == "" {
				t.Fatalf("malformed success treated as complete: %+v", snapshot)
			}
		})
	}
}

func TestFeishuClientRejectsTokenCyclesAndPageOverflow(t *testing.T) {
	for _, kind := range []string{"users", "departments"} {
		for _, cycle := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/cycle=%t", kind, cycle), func(t *testing.T) {
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					token := fmt.Sprintf("page-%d", calls)
					if cycle && calls == 3 {
						token = "page-1"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{}, "has_more": true, "page_token": token}})
				}))
				defer server.Close()
				client := newFeishuClient("app", "secret")
				client.baseURL = server.URL
				client.http = server.Client()
				client.token = "cached"
				client.tokenExpires = time.Now().Add(time.Hour)
				var err error
				if kind == "users" {
					_, err = client.listUsers(context.Background(), "dept")
				} else {
					_, err = client.listDepartments(context.Background(), "dept")
				}
				if err == nil {
					t.Fatal("unbounded pagination accepted")
				}
				want := feishuMaxPages
				if cycle {
					want = 3
				}
				if calls != want {
					t.Fatalf("requests=%d want=%d error=%v", calls, want, err)
				}
			})
		}
	}
}

func TestFeishuClientAcceptsExplicitEmptySnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[],"has_more":false}}`))
	}))
	defer server.Close()
	client := newFeishuClient("app", "secret")
	client.baseURL = server.URL
	client.http = server.Client()
	client.token = "cached"
	client.tokenExpires = time.Now().Add(time.Hour)
	snapshot := client.fetchSnapshot(context.Background())
	if snapshot.FailedDepartments != 0 || snapshot.Error != "" || len(snapshot.Employees) != 0 {
		t.Fatalf("valid empty snapshot rejected: %+v", snapshot)
	}
}

func TestFeishuTenantTokenRequiresExplicitCode(t *testing.T) {
	for _, code := range []string{"", `"code":null,`, `"code":"0",`} {
		t.Run(code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{%s"tenant_access_token":"token","expire":7200}`, code)
			}))
			defer server.Close()
			client := newFeishuClient("app", "secret")
			client.baseURL = server.URL
			client.http = server.Client()
			if _, err := client.tenantAccessToken(context.Background()); err == nil {
				t.Fatal("token without explicit integer code accepted")
			}
		})
	}
}
