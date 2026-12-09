package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCodexClassifiesUnsupportedValuesWithoutRemovingModels(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       ProviderErrorDisposition
	}{
		{"none", `{"error":{"message":"Unsupported value: 'none' is not supported with the 'gpt-6.2-sol' model. Supported values are: 'low', 'medium', 'high'."}}`, ProviderErrorClient},
		{"minimal", `{"error":{"message":"Unsupported value: 'minimal' is not supported with the 'gpt-6-sol' model. Supported values are: 'none', 'low'."}}`, ProviderErrorClient},
		{"future value", `{"error":{"message":"Unsupported value: 'future-level' is not supported with the 'future-model' model."}}`, ProviderErrorClient},
		{"other parameter", `{"error":{"message":"The parameter output_format is not supported with this model."}}`, ProviderErrorClient},
		{"ambiguous", `{"error":{"message":"This request is not supported with the model."}}`, ProviderErrorClient},
		{"model message with parameter", `{"error":{"message":"Model gpt-6-sol is not supported with this parameter value."}}`, ProviderErrorClient},
		{"conflicting model code", `{"error":{"code":"unsupported_model","message":"Unsupported value: 'future-level' is not supported with the 'gpt-6-sol' model."}}`, ProviderErrorClient},
		{"model code", `{"error":{"code":"unsupported_model","message":"The requested model is not supported."}}`, ProviderErrorModelUnsupported},
		{"model entitlement", `{"detail":"The 'gpt-5.6-sol' model is not supported when using Codex with a ChatGPT account."}`, ProviderErrorModelUnsupported},
		{"model message", `{"error":{"message":"Model gpt-retired is not supported."}}`, ProviderErrorModelUnsupported},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := classifyCodexHTTPError(http.StatusBadRequest, nil, []byte(test.body))
			if got := providerErrorDisposition(err); got != test.want {
				t.Fatalf("disposition = %q, want %q", got, test.want)
			}
			if httpErr := AsHTTPError(err); httpErr.Status != http.StatusBadRequest || httpErr.UpstreamStatus != http.StatusBadRequest {
				t.Fatalf("upstream status was not preserved: %+v", httpErr)
			}
		})
	}
	for _, body := range []map[string]any{
		{"error": map[string]any{"message": "Unsupported value: 'future-level' is not supported with the 'future-model' model."}},
		{"response": map[string]any{"error": map[string]any{"message": "Unsupported value: 'none' is not supported with the 'gpt-6.2-sol' model."}}},
	} {
		if err := codexStreamEventError(body); providerResourceModelUnsupportedError(err) {
			t.Fatalf("stream error removed a model: %v", err)
		}
	}
}

func TestCodexRejectedEffortPreservesAccountModelAcrossRequests(t *testing.T) {
	for _, test := range []struct {
		name, path, effort string
		stream             bool
	}{
		{"responses none", "/v1/responses", "none", false},
		{"responses stream minimal", "/v1/responses", "minimal", true},
		{"chat none", "/v1/chat/completions", "none", false},
		{"chat stream minimal", "/v1/chat/completions", "minimal", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server, store, secret := newCodexCompatibilityRouteTestServer(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
				calls++
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Fatal(err)
				}
				var upstream map[string]any
				if err := json.Unmarshal(body, &upstream); err != nil {
					t.Fatal(err)
				}
				reasoning, _ := upstream["reasoning"].(map[string]any)
				effort, _ := reasoning["effort"].(string)
				if effort == "medium" {
					request.Body = io.NopCloser(bytes.NewReader(body))
					return codexCompatibilityRouteResponse(t, request)
				}
				if effort != test.effort {
					t.Fatalf("upstream effort = %q, want %q", effort, test.effort)
				}
				message := fmt.Sprintf("Unsupported value: '%s' is not supported with the '%s' model. Supported values are: 'low', 'medium', 'high'.", effort, codexCompatibilityRouteModel)
				payload, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message}})
				return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(payload)), Request: request}, nil
			}))
			t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
			payload := map[string]any{"model": codexCompatibilityRouteModel, "input": "hello", "stream": test.stream, "reasoning": map[string]any{"effort": test.effort}}
			if test.path == "/v1/chat/completions" {
				payload = map[string]any{"model": codexCompatibilityRouteModel, "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "stream": test.stream, "reasoning_effort": test.effort}
			}
			response := doCodexCompatibilityRouteJSON(t, server.Handler(), test.path, payload, secret, "rejected-effort-test")
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Supported values") || calls != 1 {
				t.Fatalf("first request status=%d calls=%d body=%s", response.Code, calls, response.Body.String())
			}
			resource, ok := store.GetProviderResource("rsrc_codex_bridge_route")
			if !ok {
				t.Fatal("account resource disappeared")
			}
			models, _, cached := providerResourceCachedModels(&resource)
			if !cached || !providerResourceModelInList(codexCompatibilityRouteModel, models) {
				t.Fatalf("parameter rejection removed account model: cached=%v models=%v", cached, models)
			}
			if test.path == "/v1/responses" {
				payload["reasoning"] = map[string]any{"effort": "medium"}
			} else {
				payload["reasoning_effort"] = "medium"
			}
			response = doCodexCompatibilityRouteJSON(t, server.Handler(), test.path, payload, secret, "valid-effort-test")
			if response.Code != http.StatusOK || calls != 2 {
				t.Fatalf("valid request status=%d calls=%d body=%s", response.Code, calls, response.Body.String())
			}
		})
	}
}

func TestCodexExplicitUnsupportedModelRemovesAccountModel(t *testing.T) {
	calls := 0
	server, store, secret := newCodexCompatibilityRouteTestServer(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"unsupported_model","message":"The requested model is not supported."}}`)),
			Request:    request,
		}, nil
	}))
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	payload := map[string]any{"model": codexCompatibilityRouteModel, "input": "hello"}
	first := doCodexCompatibilityRouteJSON(t, server.Handler(), "/v1/responses", payload, secret, "unsupported-model-test")
	if first.Code != http.StatusBadRequest || !strings.Contains(first.Body.String(), `"code":"codex_model_unsupported"`) || calls != 1 {
		t.Fatalf("model rejection status=%d calls=%d body=%s", first.Code, calls, first.Body.String())
	}
	resource, ok := store.GetProviderResource("rsrc_codex_bridge_route")
	if !ok {
		t.Fatal("account resource disappeared")
	}
	models, _, _ := providerResourceCachedModels(&resource)
	if providerResourceModelInList(codexCompatibilityRouteModel, models) {
		t.Fatalf("explicitly unsupported model remains available: %v", models)
	}
	second := doCodexCompatibilityRouteJSON(t, server.Handler(), "/v1/responses", payload, secret, "unsupported-model-test-next")
	if second.Code != http.StatusServiceUnavailable || !strings.Contains(second.Body.String(), `"code":"provider_resource_model_unavailable"`) || calls != 1 {
		t.Fatalf("subsequent request status=%d calls=%d body=%s", second.Code, calls, second.Body.String())
	}
}
