package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return r(request) }

func TestUIServerGuardsTheDeviceKey(t *testing.T) {
	const address = "127.0.0.1:1234"
	reached := 0
	controller := roundTrip(func(request *http.Request) (*http.Response, error) {
		reached++
		if request.URL.Host != "controller.firekeeper" || request.Header.Get("Authorization") != "" {
			t.Errorf("the controller got %s with %v", request.URL, request.Header)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("answer")), Header: http.Header{}}, nil
	})
	ui := newUIServer(address, controller, fstest.MapFS{"index.html": {Data: []byte("page")}, "assets/a.js": {Data: []byte("script")}})
	call := func(path, host, origin, token, body string) (int, string) {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Host = host
		request.Header.Set("Origin", origin)
		request.Header.Set("Authorization", "Bearer "+token)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		return answer.Code, answer.Body.String()
	}
	const api, origin = "/firekeeper.v1.NodeService/List", "http://" + address
	for name, attempt := range map[string][3]string{
		"no token":      {address, origin, ""},
		"wrong token":   {address, origin, "x"},
		"other website": {address, "https://evil.example", ui.token},
		"renamed host":  {"evil.example", origin, ui.token},
	} {
		if code, _ := call(api, attempt[0], attempt[1], attempt[2], ""); code < 400 {
			t.Errorf("%s: got %d", name, code)
		}
	}
	if reached > 0 {
		t.Fatal("a refused call reached the controller")
	}

	link := `{"code":"` + ui.code + `"}`
	if code, _ := call("/session", address, "https://evil.example", "", link); code != http.StatusForbidden {
		t.Errorf("a code from another website: %d", code)
	}
	if code, body := call("/session", address, origin, "", link); code != 200 || !strings.Contains(body, ui.token) {
		t.Errorf("the first use of the code: %d, %s", code, body)
	}
	if code, _ := call("/session", address, origin, "", link); code != http.StatusForbidden {
		t.Errorf("the second use of the code: %d", code)
	}
	if code, body := call(api, address, origin, ui.token, ""); code != 200 || body != "answer" {
		t.Errorf("a good call: %d, %s", code, body)
	}

	ui.code, ui.codeUntil = "old", time.Now().Add(-time.Second)
	if code, _ := call("/session", address, origin, "", `{"code":"old"}`); code != http.StatusForbidden {
		t.Errorf("an old code: %d", code)
	}
	for path, want := range map[string]string{"/assets/a.js": "script", "/stacks/notes": "page", "/../../etc/passwd": "page"} {
		request := httptest.NewRequest(http.MethodGet, "http://"+address+path, nil)
		answer := httptest.NewRecorder()
		ui.ServeHTTP(answer, request)
		if answer.Body.String() != want || answer.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %d %s", path, answer.Code, answer.Body)
		}
	}
}
