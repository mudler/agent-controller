package server

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
)

func uiServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(NewHandler(&Store{}, staticTokens{}, &fakeStreamer{}))
	t.Cleanup(srv.Close)
	return srv
}

// get does not follow redirects.
func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestUIPagesServed(t *testing.T) {
	srv := uiServer(t)
	for _, p := range []string{
		"/", "/workers", "/workers/some-worker", "/workers/some-worker/approve", "/workers/some-worker/settings",
		"/workers/%3Cscript%3E", "/add-worker", "/runs", "/runs/some-run", "/logins", "/add-login", "/add-login/ssh-key", "/add-login/codex-credentials",
		"/policy", "/objects",
	} {
		resp, body := get(t, srv.URL+p)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %q", p, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if resp.Header.Get("Content-Security-Policy") != uiCSP || resp.Header.Get("Cache-Control") != "no-store" ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: headers %v", p, resp.Header)
		}
		// The page is static: nothing of the request is in it.
		if strings.Contains(body, "some-") {
			t.Errorf("%s reflects the path", p)
		}
		if strings.Count(body, "<script") != 1 || !strings.Contains(body, `<script type="module" src="/ui/app.js"></script>`) {
			t.Errorf("%s must load only /ui/app.js and have no inline script", p)
		}
	}
	if strings.Contains(uiCSP, "unsafe") || !strings.HasPrefix(uiCSP, "default-src 'none'") {
		t.Errorf("CSP = %q", uiCSP)
	}
}

func TestUIUnknownPathsStayUnknown(t *testing.T) {
	srv := uiServer(t)
	for _, p := range []string{"/nothing", "/ui/index.html", "/ui/missing.js", "/ui/", "/ui/..%2Fui.go", "/ui/..%2F..%2Fui.js"} {
		if resp, _ := get(t, srv.URL+p); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
}

func TestOldPageAddressesRedirect(t *testing.T) {
	srv := uiServer(t)
	for from, to := range map[string]string{
		"/profiles":                            "/workers",
		"/profiles/some-worker":                "/workers/some-worker/approve",
		"/profiles/%3Cscript%3E":               "/workers",
		"/profiles/%2F%2Fevil.example.com":     "/workers",
		"/profiles/a%0d%0aSet-Cookie:%20x%3d1": "/workers",
	} {
		resp, _ := get(t, srv.URL+from)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != to {
			t.Errorf("%s: %d %q, want %q", from, resp.StatusCode, resp.Header.Get("Location"), to)
		}
	}
}

// Every file of the UI, so that a new one is covered by itself.
func TestUIFilesKeepTheRules(t *testing.T) {
	srv := uiServer(t)
	files, err := fs.Glob(webFiles, "web/*")
	if err != nil || len(files) < 5 {
		t.Fatalf("files = %v, %v", files, err)
	}
	banned := []string{
		"localStorage", "sessionStorage", "indexedDB", "document.cookie", "innerHTML", "outerHTML", "insertAdjacentHTML",
		"DOMParser", "createContextualFragment", "document.write", "eval(", "new Function", "style=", "onclick", ".submit()", ".click()",
		"console.", "@import", "url(",
	}
	imports := regexp.MustCompile(`(?m)^import .* from "(.*)";$`)
	for _, f := range files {
		data, err := webFiles.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, b := range banned {
			if strings.Contains(text, b) {
				t.Errorf("%s uses %s", f, b)
			}
		}
		for _, m := range imports.FindAllStringSubmatch(text, -1) {
			if _, err := webFiles.ReadFile("web/" + path.Base(m[1])); err != nil || !strings.HasPrefix(m[1], "./") {
				t.Errorf("%s imports %q", f, m[1])
			}
		}
		if path.Base(f) == "index.html" {
			continue
		}
		resp, _ := get(t, srv.URL+"/ui/"+path.Base(f))
		want := "text/javascript"
		if strings.HasSuffix(f, ".css") {
			want = "text/css"
		}
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), want) || resp.Header.Get("Content-Security-Policy") != uiCSP {
			t.Errorf("%s: %d %v", f, resp.StatusCode, resp.Header)
		}
	}
}

// The only addresses outside the server that the pages may name are links the
// owner follows and values of the API.
func TestUILoadsNothingFromOutside(t *testing.T) {
	allowed := map[string]bool{
		"https://opencode.ai":       true,
		"https://api.openai.com/v1": true, "https://chatgpt.com": true, "https://api.anthropic.com": true, "https://github.com/settings/personal-access-tokens/new": true,
		"https://llm.example.com/v1": true, "http://www.w3.org/2000/svg": true,
	}
	files, err := fs.Glob(webFiles, "web/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		data, err := webFiles.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range regexp.MustCompile(`https?://[A-Za-z][^"'\s)\\]*`).FindAllString(string(data), -1) {
			if !allowed[u] {
				t.Errorf("%s names %s", f, u)
			}
		}
	}
}

func TestEveryLoginKindIsOffered(t *testing.T) {
	data, err := webFiles.ReadFile("web/model.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range loginKinds {
		if !regexp.MustCompile(`(?m)^  "?` + regexp.QuoteMeta(string(kind)) + `"?: \{ label: `).Match(data) {
			t.Errorf("the UI does not offer kind %s", kind)
		}
	}
}
