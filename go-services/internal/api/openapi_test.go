package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestOpenAPISpecMatchesRoutes fails when api/swagger.json documents a route that
// the router does not serve, e.g. /api/weather, which was implemented but
// never registered.
func TestOpenAPISpecMatchesRoutes(t *testing.T) {
	raw, err := os.ReadFile("../../api/swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("swagger.json is not valid JSON: %v", err)
	}

	mux := http.NewServeMux()
	RegisterRoutes(mux, nil)
	RegisterSearchRoutes(mux, nil)

	for path, ops := range spec.Paths {
		if path == "/health" { // registered in cmd/search-api/main.go
			continue
		}
		for method := range ops {
			req := httptest.NewRequest(strings.ToUpper(method), path, nil)
			if _, pattern := mux.Handler(req); pattern == "" {
				t.Errorf("%s %s is in api/swagger.json but not registered", strings.ToUpper(method), path)
			}
		}
	}
}
