package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	feishuAPIBaseURL       = "https://open.feishu.cn/open-apis"
	feishuPageSize         = 50
	feishuMaxPages         = 1000
	feishuMaxConcurrency   = 8
	feishuMaxRetries       = 3
	feishuRequestTimeout   = 30 * time.Second
	feishuTokenRefreshLead = 5 * time.Minute
)

type feishuClient struct {
	appID     string
	appSecret string
	baseURL   string
	http      *http.Client
	now       func() time.Time

	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
}

type feishuDepartment struct {
	ID             string `json:"department_id"`
	OpenDepartment string `json:"open_department_id"`
	Name           string `json:"name"`
	ParentID       string `json:"-"`
}

type feishuUserStatus struct {
	Activated bool `json:"is_activated"`
	Resigned  bool `json:"is_resigned"`
	Frozen    bool `json:"is_frozen"`
	Unjoin    bool `json:"is_unjoin"`
	Exited    bool `json:"is_exited"`
}

type feishuUser struct {
	OpenID      string           `json:"open_id"`
	UnionID     string           `json:"union_id"`
	UserID      string           `json:"user_id"`
	Name        string           `json:"name"`
	EmployeeNo  string           `json:"employee_no"`
	JobTitle    string           `json:"job_title"`
	JoinTime    int64            `json:"join_time"`
	EnName      string           `json:"en_name"`
	Avatar      json.RawMessage  `json:"avatar"`
	City        string           `json:"city"`
	Country     string           `json:"country"`
	Description string           `json:"description"`
	Manager     bool             `json:"is_tenant_manager"`
	Status      feishuUserStatus `json:"status"`
}

type feishuEmployeeSnapshot struct {
	User          feishuUser
	DepartmentIDs []string
}

type feishuSnapshot struct {
	Departments       map[string]feishuDepartment
	Employees         map[string]feishuEmployeeSnapshot // keyed by union_id
	FailedDepartments int
	Error             string
}

type feishuEnvelope[T any] struct {
	Code *int   `json:"code"`
	Msg  string `json:"msg"`
	Data T      `json:"data"`
}

type feishuPage[T any] struct {
	Items     []T    `json:"items"`
	HasMore   bool   `json:"has_more"`
	PageToken string `json:"page_token"`
}

// UnmarshalJSON distinguishes explicit empty pages from missing or malformed data.
func (p *feishuPage[T]) UnmarshalJSON(data []byte) error {
	var raw struct {
		Items     json.RawMessage `json:"items"`
		HasMore   *bool           `json:"has_more"`
		PageToken string          `json:"page_token"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	items := bytes.TrimSpace(raw.Items)
	if len(items) == 0 || items[0] != '[' {
		return errors.New("Feishu page items must be an explicit array")
	}
	if raw.HasMore == nil {
		return errors.New("Feishu page has_more must be an explicit boolean")
	}
	if err := json.Unmarshal(items, &p.Items); err != nil {
		return err
	}
	p.HasMore, p.PageToken = *raw.HasMore, raw.PageToken
	return nil
}

type feishuTokenResponse struct {
	Code              *int   `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int64  `json:"expire"`
}

func newFeishuClient(appID, appSecret string) *feishuClient {
	return &feishuClient{
		appID: appID, appSecret: appSecret, baseURL: feishuAPIBaseURL,
		http: &http.Client{Timeout: feishuRequestTimeout}, now: time.Now,
	}
}

func (c *feishuClient) tenantAccessToken(ctx context.Context) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token != "" && c.now().Add(feishuTokenRefreshLead).Before(c.tokenExpires) {
		return c.token, nil
	}
	if strings.TrimSpace(c.appID) == "" || strings.TrimSpace(c.appSecret) == "" {
		return "", errors.New("Feishu app credentials are not configured")
	}

	endpoint, err := c.endpoint("/auth/v3/tenant_access_token/internal", nil)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{"app_id": c.appID, "app_secret": c.appSecret})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("request Feishu tenant token: %w", err)
	}
	var result feishuTokenResponse
	if err := decodeFeishuResponse(resp, &result); err != nil {
		return "", err
	}
	if result.Code == nil {
		return "", errors.New("Feishu tenant token response is missing code")
	}
	if *result.Code != 0 {
		return "", fmt.Errorf("Feishu tenant token error %d: %s", *result.Code, result.Msg)
	}
	if result.TenantAccessToken == "" || result.Expire <= 0 {
		return "", errors.New("Feishu tenant token response is incomplete")
	}
	c.token = result.TenantAccessToken
	c.tokenExpires = c.now().Add(time.Duration(result.Expire) * time.Second)
	return c.token, nil
}

func (c *feishuClient) listDepartments(ctx context.Context, parentID string) ([]feishuDepartment, error) {
	var out []feishuDepartment
	pageToken := ""
	seenTokens := map[string]bool{}
	for pageNumber := 0; pageNumber < feishuMaxPages; pageNumber++ {
		query := url.Values{
			"department_id_type": {"department_id"},
			"page_size":          {strconv.Itoa(feishuPageSize)},
		}
		if pageToken != "" {
			query.Set("page_token", pageToken)
		}
		var page feishuPage[feishuDepartment]
		path := "/contact/v3/departments/" + url.PathEscape(parentID) + "/children"
		if err := c.get(ctx, path, query, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if !page.HasMore {
			return out, nil
		}
		if page.PageToken == "" || seenTokens[page.PageToken] {
			return nil, errors.New("Feishu department pagination returned an invalid page token")
		}
		seenTokens[page.PageToken] = true
		pageToken = page.PageToken
	}
	return nil, fmt.Errorf("Feishu pagination exceeded %d pages", feishuMaxPages)
}

func (c *feishuClient) listUsers(ctx context.Context, departmentID string) ([]feishuUser, error) {
	var out []feishuUser
	pageToken := ""
	seenTokens := map[string]bool{}
	for pageNumber := 0; pageNumber < feishuMaxPages; pageNumber++ {
		query := url.Values{
			"department_id":      {departmentID},
			"department_id_type": {"department_id"},
			"page_size":          {strconv.Itoa(feishuPageSize)},
			"user_id_type":       {"open_id"},
		}
		if pageToken != "" {
			query.Set("page_token", pageToken)
		}
		var page feishuPage[feishuUser]
		if err := c.get(ctx, "/contact/v3/users/find_by_department", query, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if !page.HasMore {
			return out, nil
		}
		if page.PageToken == "" || seenTokens[page.PageToken] {
			return nil, errors.New("Feishu user pagination returned an invalid page token")
		}
		seenTokens[page.PageToken] = true
		pageToken = page.PageToken
	}
	return nil, fmt.Errorf("Feishu pagination exceeded %d pages", feishuMaxPages)
}

func (c *feishuClient) get(ctx context.Context, path string, query url.Values, target any) error {
	token, err := c.tenantAccessToken(ctx)
	if err != nil {
		return err
	}
	endpoint, err := c.endpoint(path, query)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := c.client().Do(req)
		if err != nil {
			return fmt.Errorf("request Feishu %s: %w", path, err)
		}
		if retryableFeishuStatus(resp.StatusCode) && attempt < feishuMaxRetries {
			resp.Body.Close()
			if err := waitFeishuRetry(ctx, attempt); err != nil {
				return err
			}
			continue
		}
		var result feishuEnvelope[json.RawMessage]
		err = decodeFeishuResponse(resp, &result)
		if err != nil {
			return err
		}
		if result.Code == nil {
			return errors.New("Feishu API response is missing code")
		}
		if *result.Code != 0 {
			return fmt.Errorf("Feishu API error %d: %s", *result.Code, result.Msg)
		}
		if len(result.Data) == 0 || string(result.Data) == "null" {
			return errors.New("Feishu API response is missing data")
		}
		if err := json.Unmarshal(result.Data, target); err != nil {
			return fmt.Errorf("decode Feishu %s response: %w", path, err)
		}
		return nil
	}
}

func (c *feishuClient) endpoint(path string, query url.Values) (string, error) {
	base, err := url.Parse(c.baseURL)
	if err != nil {
		return "", err
	}
	joined, err := url.JoinPath(base.String(), path)
	if err != nil {
		return "", err
	}
	endpoint, err := url.Parse(joined)
	if err != nil {
		return "", err
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

func (c *feishuClient) client() *http.Client {
	if c.http == nil {
		return http.DefaultClient
	}
	return c.http
}

func decodeFeishuResponse(resp *http.Response, target any) error {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if retryableFeishuStatus(resp.StatusCode) {
			return fmt.Errorf("Feishu HTTP status %d after retries", resp.StatusCode)
		}
		return fmt.Errorf("Feishu HTTP status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(target); err != nil {
		return fmt.Errorf("decode Feishu response: %w", err)
	}
	return nil
}

func retryableFeishuStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func waitFeishuRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(1<<attempt) * 200 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *feishuClient) fetchSnapshot(ctx context.Context) feishuSnapshot {
	snapshot := feishuSnapshot{
		Departments: make(map[string]feishuDepartment),
		Employees:   make(map[string]feishuEmployeeSnapshot),
	}
	// Department 0 is a traversal root, not a real Feishu department row.
	root := feishuDepartment{ID: "0", Name: "(root)"}
	snapshot.Departments[root.ID] = root
	frontier := []feishuDepartment{root}
	for len(frontier) > 0 {
		type result struct {
			parentID string
			children []feishuDepartment
			err      error
		}
		results := make(chan result, len(frontier))
		sem := make(chan struct{}, feishuMaxConcurrency)
		var wg sync.WaitGroup
		for _, parent := range frontier {
			parent := parent
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					results <- result{parentID: parent.ID, err: ctx.Err()}
					return
				}
				defer func() { <-sem }()
				children, err := c.listDepartments(ctx, parent.ID)
				results <- result{parentID: parent.ID, children: children, err: err}
			}()
		}
		wg.Wait()
		close(results)
		frontier = frontier[:0]
		for result := range results {
			if result.err != nil {
				snapshot.addFailure(fmt.Errorf("list child departments for %q: %w", result.parentID, result.err))
				continue
			}
			for _, department := range result.children {
				if department.ID == "" {
					snapshot.addFailure(fmt.Errorf("department under %q is missing department_id", result.parentID))
					continue
				}
				if _, exists := snapshot.Departments[department.ID]; exists {
					continue
				}
				department.ParentID = result.parentID
				snapshot.Departments[department.ID] = department
				frontier = append(frontier, department)
			}
		}
	}

	departmentIDs := make([]string, 0, len(snapshot.Departments))
	for id := range snapshot.Departments {
		departmentIDs = append(departmentIDs, id)
	}
	sort.Strings(departmentIDs)
	type userResult struct {
		departmentID string
		users        []feishuUser
		err          error
	}
	userResults := make(chan userResult, len(departmentIDs))
	sem := make(chan struct{}, feishuMaxConcurrency)
	var wg sync.WaitGroup
	for _, departmentID := range departmentIDs {
		departmentID := departmentID
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				userResults <- userResult{departmentID: departmentID, err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			users, err := c.listUsers(ctx, departmentID)
			userResults <- userResult{departmentID: departmentID, users: users, err: err}
		}()
	}
	wg.Wait()
	close(userResults)
	for result := range userResults {
		if result.err != nil {
			snapshot.addFailure(fmt.Errorf("list users for department %q: %w", result.departmentID, result.err))
			continue
		}
		for _, user := range result.users {
			if user.OpenID == "" || user.UnionID == "" {
				snapshot.addFailure(fmt.Errorf("employee in department %q is missing open_id or union_id", result.departmentID))
				continue
			}
			entry := snapshot.Employees[user.UnionID]
			entry.User = user
			if result.departmentID != "0" && !containsFeishuString(entry.DepartmentIDs, result.departmentID) {
				entry.DepartmentIDs = append(entry.DepartmentIDs, result.departmentID)
			}
			snapshot.Employees[user.UnionID] = entry
		}
	}
	for id, employee := range snapshot.Employees {
		sort.Strings(employee.DepartmentIDs)
		snapshot.Employees[id] = employee
	}
	return snapshot
}

func (s *feishuSnapshot) addFailure(err error) {
	s.FailedDepartments++
	if s.Error == "" {
		s.Error = err.Error()
	}
}

func containsFeishuString(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}

// Keep stable ordering for tests, summaries and callers that serialize a snapshot.
func (s feishuSnapshot) sortedDepartmentIDs() []string {
	ids := make([]string, 0, len(s.Departments))
	for id := range s.Departments {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s feishuSnapshot) sortedEmployeeIDs() []string {
	ids := make([]string, 0, len(s.Employees))
	for id := range s.Employees {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
