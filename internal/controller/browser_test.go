package controller

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestBrowserAppearance(t *testing.T) {
	files := fstest.MapFS{
		"index.html":            {Data: []byte("carbon")},
		"bonfire/index.html":    {Data: []byte("bonfire")},
		"bonfire/assets/app.js": {Data: []byte("script")},
	}
	browser := newBrowserServer(nil, nil, files)
	for _, test := range []struct{ path, choice, want string }{
		{"/", "", "carbon"},
		{"/stacks/example", "bonfire", "bonfire"},
		{"/settings", "", "carbon"},
		{"/settings", "carbon", "carbon"},
		{"/settings", "../bonfire", "carbon"},
		{"/bonfire/assets/app.js", "carbon", "script"},
	} {
		request := httptest.NewRequest("GET", "https://home.example"+test.path, nil)
		request.TLS = &tls.ConnectionState{ServerName: request.Host}
		if test.choice != "" {
			request.AddCookie(&http.Cookie{Name: "__Host-firekeeper-appearance", Value: test.choice})
		}
		answer := httptest.NewRecorder()
		browser.ServeHTTP(answer, request)
		if answer.Code != 200 || answer.Body.String() != test.want || answer.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s with %q: got %d %q", test.path, test.choice, answer.Code, answer.Body.String())
		}
	}
}
