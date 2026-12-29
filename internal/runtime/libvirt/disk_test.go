package libvirt

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

func TestDownloadErrors(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirect" {
			http.Redirect(writer, request, "/503", http.StatusFound)
			return
		}
		status, _ := strconv.Atoi(request.URL.Path[1:])
		writer.WriteHeader(status)
	}))
	defer server.Close()
	for address, want := range map[string]bool{
		server.URL + "/503":      true,
		server.URL + "/429":      true,
		"http://127.0.0.1:1/x":   true,
		server.URL + "/404":      false,
		server.URL + "/200":      false, // an empty file
		server.URL + "/redirect": false, // without TLS and without a checksum
	} {
		_, err := download(t.Context(), runtime.BaseRequest{Image: address})
		if err == nil || errors.Is(err, runtime.ErrImageUnavailable) != want {
			t.Errorf("%s: %v", address, err)
		}
	}
}
