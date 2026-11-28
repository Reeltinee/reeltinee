package api

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestClientAPIContract keeps server/docs/client-api.md honest: every endpoint a
// native client is documented to use is in the OpenAPI description, which
// TestOpenAPISpec in turn keeps in step with the registered routes. A
// server change that drops or renames one of them fails here first.
func TestClientAPIContract(t *testing.T) {
	doc, err := os.ReadFile("../../docs/client-api.md")
	if err != nil {
		t.Fatalf("read the contract: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapiJSON, &spec); err != nil {
		t.Fatalf("openapi.json: %v", err)
	}
	row := regexp.MustCompile(`(?m)^\| (GET|PUT|POST|PATCH|DELETE) \| (/api/v1/\S*) \| (\d+\.\d+\.\d+) \|`)
	rows := row.FindAllStringSubmatch(string(doc), -1)
	if len(rows) < 20 {
		t.Fatalf("found %d endpoint rows in server/docs/client-api.md; the table's layout changed?", len(rows))
	}
	for _, r := range rows {
		method, path := strings.ToLower(r[1]), r[2]
		if _, ok := spec.Paths[path][method]; !ok {
			t.Errorf("server/docs/client-api.md lists %s %s, which openapi.json doesn't describe", r[1], path)
		}
	}
	if !strings.Contains(string(doc), `"api_version": "1"`) {
		t.Errorf("the contract's discovery example should show api_version 1, as GET /api/v1/server answers")
	}
}
