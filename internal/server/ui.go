package server

import (
	"embed"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

//go:embed web/index.html web/app.css web/*.js
var webFiles embed.FS

// uiCSP allows only same-origin scripts, styles and API calls. The page has no
// inline script or style, loads nothing from elsewhere and stores nothing.
const uiCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
	"img-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'"

// uiRoutes are the addresses of the pages. Each serves the same static page;
// its script reads the address.
var uiRoutes = []string{
	"/{$}", "/workers", "/workers/{name}", "/workers/{name}/{view}", "/add-worker", "/runs", "/runs/{name}",
	"/logins", "/add-login", "/add-login/{kind}", "/policy", "/objects",
}

var uiName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

// mountUI serves the web UI. It holds no data; it calls the API with the token
// the owner types in.
func mountUI(mux *http.ServeMux) {
	serve := func(w http.ResponseWriter, name, contentType string) {
		data, err := webFiles.ReadFile("web/" + name)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Security-Policy", uiCSP)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(data)
	}
	for _, route := range uiRoutes {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, _ *http.Request) {
			serve(w, "index.html", "text/html; charset=utf-8")
		})
	}
	mux.HandleFunc("GET /ui/{file}", func(w http.ResponseWriter, r *http.Request) {
		switch file := r.PathValue("file"); {
		case strings.HasSuffix(file, ".js"):
			serve(w, file, "text/javascript; charset=utf-8")
		case file == "app.css":
			serve(w, file, "text/css; charset=utf-8")
		default:
			http.NotFound(w, r)
		}
	})
	// The addresses of the earlier Profiles page, which agents hand out as
	// the link to a review.
	mux.HandleFunc("GET /profiles", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/workers", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /profiles/{name}", func(w http.ResponseWriter, r *http.Request) {
		target := "/workers"
		if name := r.PathValue("name"); uiName.MatchString(name) {
			target = "/workers/" + url.PathEscape(name) + "/approve"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	})
}
