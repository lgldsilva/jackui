package handlers

// docs/api/openapi.yaml pins the shape of a POST /api/auth/device/token failure
// after the single-use pairing was consumed (code=pairing_consumed + the legacy
// message): TestDeviceTokenResponsesMatchSpec checks the handler's real answers
// match it; this checks the spec is strict enough to refuse anything else.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/lgldsilva/jackui/internal/middleware"
)

// validateTokenAnswer checks one /device/token answer against the spec.
func validateTokenAnswer(t *testing.T, router routers.Router, status int, body string) error {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/device/token", strings.NewReader(`{"deviceCode":"dc"}`))
	req.Header.Set("Content-Type", "application/json")
	route, params, err := router.FindRoute(req)
	if err != nil {
		t.Fatalf("route: %v", err)
	}
	return openapi3filter.ValidateResponse(context.Background(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 status,
		Header:                 http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:                   io.NopCloser(bytes.NewReader([]byte(body))),
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	})
}

func TestDeviceTokenSpecPinsPairingConsumed(t *testing.T) {
	router, err := legacy.NewRouter(loadSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		status int
		body   string
		ok     bool
	}{
		{http.StatusServiceUnavailable, `{"error":"` + deviceUnavailableMsg + `","code":"` + codePairingConsumed + `"}`, true},
		{http.StatusInternalServerError, `{"error":"` + errTokenSigningFailed + `","code":"` + codePairingConsumed + `"}`, true},
		// The status-derived code the handler sent before pairing_consumed.
		{http.StatusServiceUnavailable, `{"error":"` + deviceUnavailableMsg + `","code":"service_unavailable"}`, false},
		{http.StatusInternalServerError, `{"error":"` + errTokenSigningFailed + `","code":"internal_error"}`, false},
		{http.StatusInternalServerError, `{"error":"` + errTokenSigningFailed + `"}`, false},
		// Answers from in front of the handler, or the messages swapped.
		{http.StatusServiceUnavailable, `{"error":"` + middleware.ErrPrimaryReadOnly + `"}`, false},
		{http.StatusServiceUnavailable, `{"error":"` + errTokenSigningFailed + `","code":"` + codePairingConsumed + `"}`, false},
		{http.StatusInternalServerError, `{"error":"internal error","code":"` + codePairingConsumed + `"}`, false},
	}
	for _, tc := range cases {
		err := validateTokenAnswer(t, router, tc.status, tc.body)
		if (err == nil) != tc.ok {
			t.Errorf("%d %s: spec match = %v, want %v (%v)", tc.status, tc.body, err == nil, tc.ok, err)
		}
	}
}
