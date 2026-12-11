package handlers

// The User schema in docs/api/openapi.yaml documents exactly what auth.User
// serialises (#380 follow-up: the Android client is generated from the spec).

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../docs/api/openapi.yaml")
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("spec invalid: %v", err)
	}
	return doc
}

// specType is the OpenAPI type (and format) a Go field kind serialises to.
func specType(ft reflect.Type) (typ, format string) {
	switch {
	case ft == reflect.TypeOf(time.Time{}):
		return "string", "date-time"
	case ft.Kind() == reflect.String:
		return "string", ""
	case ft.Kind() == reflect.Bool:
		return "boolean", ""
	case ft.Kind() >= reflect.Int && ft.Kind() <= reflect.Int64:
		return "integer", ""
	}
	return ft.String(), ""
}

func TestOpenAPIUserSchemaMatchesAuthUser(t *testing.T) {
	ref := loadSpec(t).Components.Schemas["User"]
	if ref == nil || ref.Value == nil {
		t.Fatal("spec has no User schema")
	}
	schema := ref.Value
	rt := reflect.TypeOf(auth.User{})
	var goFields, required []string
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		tag := f.Tag.Get("json")
		name, opts, _ := strings.Cut(tag, ",")
		if name == "-" || !f.IsExported() {
			continue
		}
		goFields = append(goFields, name)
		if !strings.Contains(opts, "omitempty") {
			required = append(required, name)
		}
		prop := schema.Properties[name]
		if prop == nil || prop.Value == nil {
			t.Errorf("auth.User.%s (json %q) is not documented in the User schema", f.Name, name)
			continue
		}
		typ, format := specType(f.Type)
		if !prop.Value.Type.Is(typ) || prop.Value.Format != format {
			t.Errorf("User.%s: spec type %v/%q, Go serialises %s/%q", name, prop.Value.Type, prop.Value.Format, typ, format)
		}
	}
	var specFields []string
	for name := range schema.Properties {
		specFields = append(specFields, name)
	}
	sort.Strings(goFields)
	sort.Strings(specFields)
	if strings.Join(goFields, ",") != strings.Join(specFields, ",") {
		t.Errorf("User properties = %v, auth.User serialises %v", specFields, goFields)
	}
	want := append([]string(nil), required...)
	got := append([]string(nil), schema.Required...)
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("User required = %v, but auth.User always serialises %v", got, want)
	}
}

// The enums the spec advertises are exactly the values the server emits.
func TestOpenAPIUserEnumsMatchAuth(t *testing.T) {
	props := loadSpec(t).Components.Schemas["User"].Value.Properties
	check := func(field string, want ...string) {
		t.Helper()
		p := props[field]
		if p == nil || p.Value == nil {
			t.Fatalf("User.%s missing", field)
		}
		var got []string
		for _, v := range p.Value.Enum {
			got = append(got, v.(string))
		}
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("User.%s enum = %v, want %v", field, got, want)
		}
	}
	check("role", string(auth.RoleAdmin), string(auth.RoleUser), string(auth.RoleGuest))
	check("status", string(auth.StatusActive), string(auth.StatusPending), string(auth.StatusDisabled))
}

// Every DeviceToken answer a TV acts on (200 with the full User, the RFC 8628
// 400s, the post-consume 503/500 code=pairing_consumed) validates against the spec.
func TestDeviceTokenResponsesMatchSpec(t *testing.T) {
	router, err := legacy.NewRouter(loadSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	full := func(id int) (*auth.User, error) {
		return &auth.User{ID: id, Username: "alice", Email: "a@x.test", Role: auth.RoleUser, Status: auth.StatusActive,
			EmailVerified: true, MfaEnabled: true, NtfyTopic: "t", CreatedAt: time.Now()}, nil
	}
	cases := []struct {
		name  string
		store *fakeDeviceStore
		tm    deviceSigner
		want  int
	}{
		{"approved", &fakeDeviceStore{user: full}, testTM(), http.StatusOK},
		{"denied", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, auth.ErrUserNotFound }}, testTM(), http.StatusBadRequest},
		{"db down", &fakeDeviceStore{user: func(int) (*auth.User, error) { return nil, errPGDown }}, testTM(), http.StatusServiceUnavailable},
		{"key persist down", &fakeDeviceStore{create: func(int, auth.DeviceKeyMeta) (string, int64, error) { return "", 0, errPGDown }}, testTM(), http.StatusServiceUnavailable},
		{"signing fails", &fakeDeviceStore{user: full}, brokenSigner{}, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow := auth.NewDeviceFlow()
			code := approvedDeviceCode(t, flow, 3)
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.POST("/api/auth/device/token", DeviceToken(flow, tc.store, tc.tm))
			body := `{"deviceCode":"` + code + `"}`
			req := httptest.NewRequest(http.MethodPost, "/api/auth/device/token", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			route, params, err := router.FindRoute(req)
			if err != nil {
				t.Fatal(err)
			}
			in := &openapi3filter.ResponseValidationInput{
				RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
				Status:                 w.Code,
				Header:                 w.Header(),
				Body:                   io.NopCloser(bytes.NewReader(w.Body.Bytes())),
				// An undocumented status must fail, not be skipped.
				Options: &openapi3filter.Options{IncludeResponseStatus: true},
			}
			if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
				t.Fatalf("%d does not match the spec: %v", w.Code, err)
			}
		})
	}
}
