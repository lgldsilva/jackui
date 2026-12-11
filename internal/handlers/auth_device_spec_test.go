package handlers

// #377: the device-key answers a TV acts on (200 session, 401
// invalid_device_key, 503 keep-the-key) match docs/api/openapi.yaml.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

func TestDeviceKeyResponsesMatchSpec(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../docs/api/openapi.yaml")
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatalf("spec router: %v", err)
	}
	invalid := func(string) (*auth.DeviceKey, error) { return nil, auth.ErrDeviceKeyInvalid }
	down := func(string) (*auth.DeviceKey, error) { return nil, errPGDown }
	pinRequired := func(*auth.DeviceKey, string) error { return auth.ErrDevicePINRequired }
	cases := []struct {
		method, path string
		h            gin.HandlerFunc
		want         int
	}{
		{http.MethodPost, "/api/auth/device/session", DeviceSession(&fakeDeviceStore{}, testTM()), http.StatusOK},
		{http.MethodPost, "/api/auth/device/session", DeviceSession(&fakeDeviceStore{lookup: invalid}, testTM()), http.StatusUnauthorized},
		{http.MethodPost, "/api/auth/device/session", DeviceSession(&fakeDeviceStore{lookup: down}, testTM()), http.StatusServiceUnavailable},
		{http.MethodPost, "/api/auth/device/session", DeviceSession(&fakeDeviceStore{pin: pinRequired}, testTM()), http.StatusUnauthorized},
		{http.MethodGet, "/api/auth/device/profiles", DeviceProfiles(&fakeDeviceStore{}), http.StatusOK},
		{http.MethodGet, "/api/auth/device/profiles", DeviceProfiles(&fakeDeviceStore{lookup: invalid}), http.StatusUnauthorized},
		{http.MethodGet, "/api/auth/device/profiles", DeviceProfiles(&fakeDeviceStore{lookup: down}), http.StatusServiceUnavailable},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%d_%s_%d", i, tc.path, tc.want), func(t *testing.T) {
			checkDeviceResponse(t, router, tc.method, tc.path, tc.h, tc.want)
		})
	}
}

func checkDeviceResponse(t *testing.T, router routers.Router, method, path string, h gin.HandlerFunc, want int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Handle(method, path, h)
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Device "+auth.DeviceKeyPrefix+"abc")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s = %d, want %d", method, path, w.Code, want)
	}
	route, params, err := router.FindRoute(req)
	if err != nil {
		t.Fatalf("route %s: %v", path, err)
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 w.Code,
		Header:                 w.Header(),
		Body:                   io.NopCloser(bytes.NewReader(w.Body.Bytes())),
	}
	if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
		t.Fatalf("%s %s (%d) does not match the spec: %v", method, path, w.Code, err)
	}
}
