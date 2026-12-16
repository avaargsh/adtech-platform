package demoweb

import (
	"embed"
	"net/http"
)

//go:embed assets/index.html assets/console.css assets/console.js
var consoleAssets embed.FS

func serveAsset(w http.ResponseWriter, r *http.Request) bool {
	var file, contentType string
	switch r.URL.Path {
	case "/":
		file, contentType = "assets/index.html", "text/html; charset=utf-8"
	case "/assets/console.css":
		file, contentType = "assets/console.css", "text/css; charset=utf-8"
	case "/assets/console.js":
		file, contentType = "assets/console.js", "text/javascript; charset=utf-8"
	default:
		return false
	}
	if r.URL.RawQuery != "" {
		writeJSON(w, 400, map[string]string{"error": "invalid_query"})
		return true
	}
	data, err := consoleAssets.ReadFile(file)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "evidence_unavailable"})
		return true
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(200)
	_, _ = w.Write(data)
	return true
}
