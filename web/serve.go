package web

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Carbon and the editor add style elements, so styles need the exception.
const contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// ServeFile answers with a file of the UI.
func ServeFile(files fs.FS, writer http.ResponseWriter, request *http.Request, bonfire bool) {
	header := writer.Header()
	header.Set("Content-Security-Policy", contentPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	name := strings.TrimPrefix(path.Clean(request.URL.Path), "/")
	if information, err := fs.Stat(files, name); err == nil && !information.IsDir() {
		http.ServeFileFS(writer, request, files, name)
		return
	}
	// Every other path is a screen of the UI.
	index := "index.html"
	if bonfire {
		index = "bonfire/index.html"
	}
	page, err := fs.ReadFile(files, index)
	if err != nil {
		http.Error(writer, "this program was built without the UI. Run `npm run build` in web/ first", http.StatusNotFound)
		return
	}
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	writer.Write(page)
}
