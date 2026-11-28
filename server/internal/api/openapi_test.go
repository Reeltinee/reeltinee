package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestOpenAPISpec keeps the embedded description in step with the routes
// the server registers: every registered operation is described, and the
// description invents no operation.
func TestOpenAPISpec(t *testing.T) {
	var doc struct {
		OpenAPI string                                `json:"openapi"`
		Paths   map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapiJSON, &doc); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("openapi version %q, want 3.1.x", doc.OpenAPI)
	}

	methods := map[string]bool{
		"get": true, "put": true, "post": true, "delete": true,
		"patch": true, "head": true, "options": true, "trace": true,
	}
	described := map[string]bool{}
	for path, item := range doc.Paths {
		for key, raw := range item {
			if !methods[key] {
				t.Errorf("path %q has an unexpected key %q", path, key)
				continue
			}
			// An operation only some builds have (x-reeltinee-build-tag;
			// keep.go's seerr) is described whether or not this one has it.
			var op struct {
				Tag string `json:"x-reeltinee-build-tag"`
			}
			json.Unmarshal(raw, &op)
			if op.Tag != "" && !(op.Tag == "seerr" && keepBuilt) {
				continue
			}
			described[strings.ToUpper(key)+" "+path] = true
		}
	}

	registered := map[string]bool{}
	for _, route := range newEnv(t).api.Routes() {
		registered[route] = true
	}
	for route := range registered {
		if !described[route] {
			t.Errorf("route %s is registered but missing from the spec", route)
		}
	}
	for route := range described {
		if !registered[route] {
			t.Errorf("spec describes %s, which isn't a registered route", route)
		}
	}
}

func TestOpenAPIServed(t *testing.T) {
	e := newEnv(t)
	w := e.do("GET", "/api/v1/openapi.json", "", nil)
	expect(t, w, http.StatusOK, "")
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type %q, want application/json", got)
	}
	var doc struct {
		OpenAPI string `json:"openapi"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("served description is not valid JSON: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("served openapi version %q, want 3.1.x", doc.OpenAPI)
	}
}
