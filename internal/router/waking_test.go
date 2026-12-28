package router

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// wakingHost answers only after its wake.
type wakingHost struct {
	awake chan struct{}
}

func (h wakingHost) dial(ctx context.Context, _ model.RouteTarget) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, wakeLimit)
	defer cancel()
	select {
	case <-h.awake:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	connection, app := net.Pipe()
	go func() {
		defer app.Close()
		if _, err := app.Read(make([]byte, 4096)); err == nil {
			io.WriteString(app, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 5\r\n\r\nnotes")
		}
	}()
	return connection, nil
}

func ask(router http.Handler, accept string) (*httptest.ResponseRecorder, time.Duration) {
	request := httptest.NewRequest(http.MethodGet, "http://notes.local/list?all=1", nil)
	request.Header.Set("Accept", accept)
	recorder := httptest.NewRecorder()
	started := time.Now()
	router.ServeHTTP(recorder, request)
	return recorder, time.Since(started)
}

const (
	browser = "text/html,application/xhtml+xml,*/*;q=0.8"
	program = "*/*"
)

func newWakingRouter(sleeps bool) (*Router, wakingHost) {
	host := wakingHost{make(chan struct{})}
	router := New(host.dial, slog.New(slog.DiscardHandler))
	target := model.RouteTarget{Host: "notes.local"}
	if sleeps {
		target.NetworkCard.Address = []byte{2, 0, 0, 0, 0, 1}
	}
	router.SetTargets([]model.RouteTarget{target})
	return router, host
}

func TestWakingPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router, host := newWakingRouter(true)
		time.AfterFunc(20*time.Second, func() { close(host.awake) })
		go func() {
			if answer, took := ask(router, program); answer.Body.String() != "notes" || took != 20*time.Second {
				t.Errorf("a program got %d %q after %s", answer.Code, answer.Body, took)
			}
		}()
		pages := 0
		for {
			answer, took := ask(router, browser)
			if answer.Body.String() == "notes" {
				break
			}
			pages++
			if answer.Code != http.StatusServiceUnavailable || !strings.Contains(answer.Body.String(), "location.reload()") || !strings.Contains(answer.Body.String(), "is waking up") || took != pageDelay {
				t.Fatalf("a browser got %d %q after %s", answer.Code, answer.Body, took)
			}
			time.Sleep(time.Second)
		}
		if pages != 5 {
			t.Errorf("the browser got the app after %d pages", pages)
		}
		synctest.Wait()
		time.Sleep(time.Minute) // idle connections end
	})
}

func TestWakingPageEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router, _ := newWakingRouter(true)
		load := func() (time.Duration, string) {
			started := time.Now()
			for {
				answer, _ := ask(router, browser)
				if !strings.Contains(answer.Body.String(), "location.reload()") {
					return time.Since(started), answer.Body.String()
				}
				time.Sleep(time.Second)
			}
		}
		for range 2 { // the second time a person loads the page again
			if took, page := load(); took < wakeLimit || took > wakeLimit+10*time.Second || !strings.Contains(page, "did not wake up") {
				t.Errorf("after %s: %s", took, page)
			}
		}
		time.Sleep(2 * time.Minute)
	})
}

// TestNoWakingPage covers a host that never sleeps. Its page waits as before.
func TestNoWakingPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router, host := newWakingRouter(false)
		time.AfterFunc(20*time.Second, func() { close(host.awake) })
		if answer, took := ask(router, browser); answer.Body.String() != "notes" || took != 20*time.Second {
			t.Errorf("%d %q after %s", answer.Code, answer.Body, took)
		}
		time.Sleep(time.Minute)
	})
}
