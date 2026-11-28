package api

import (
	_ "embed"
	"net/http"
)

// openapiJSON is the OpenAPI description of the server's HTTP API.
//
//go:embed openapi.json
var openapiJSON []byte

// openapiSpec serves the embedded description. It is public so clients can
// read the API before signing in.
func (s *Service) openapiSpec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(openapiJSON)
}
