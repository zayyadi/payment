package api

import (
	"net/http"

	"payments/internal/platform/httpx"
)

// swaggerHTML is a minimal Swagger UI page. The UI bundle is loaded from unpkg
// (needs internet in the browser) and the spec is fetched from the same origin at
// /openapi.yaml, so "Try it out" is not blocked by CORS.
const swaggerHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Payments API — Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
  <style>body { margin: 0; } .topbar { display: none; }</style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    window.ui = SwaggerUIBundle({
      url: "/openapi.yaml",
      dom_id: "#swagger-ui",
      deepLinking: true,
      persistAuthorization: true,
      displayRequestDuration: true,
      tryItOutEnabled: true
    });
  </script>
</body>
</html>`

// handleDocs serves the Swagger UI page.
func (d Deps) handleDocs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(swaggerHTML))
}

// handleOpenAPISpec serves the OpenAPI document.
func (d Deps) handleOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	if len(d.OpenAPISpec) == 0 {
		httpx.WriteError(w, http.StatusNotFound, "spec_unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(d.OpenAPISpec)
}
