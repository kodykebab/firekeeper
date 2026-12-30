package tests

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/source"
)

// packedFunctions packs a directory as `fk deploy` does.
func packedFunctions(t *testing.T, files map[string]string) string {
	t.Helper()
	directory := t.TempDir()
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	var packed bytes.Buffer
	if err := source.Pack(&packed, directory, source.FunctionsDockerfile); err != nil {
		t.Fatal(err)
	}
	return packed.String()
}

// call sends a request to port 8080 and returns the status and the body.
func (h *host) call(id, method, address, body string) string {
	h.Helper()
	ticket, err := h.admin.ticket(h.Context(), id, 8080)
	if err != nil {
		h.Fatal(err)
	}
	connection, err := h.admin.open(h.Context(), ticket)
	if err != nil {
		h.Fatal(err)
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(connection, "%s %s HTTP/1.1\r\nHost: tools.local\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s", method, address, len(body), body)
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: method})
	if err != nil {
		h.Fatal(err)
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		h.Fatal(err)
	}
	return strings.TrimSpace(fmt.Sprint(response.StatusCode, " ", strings.Repeat("cookie ", len(response.Cookies())), string(answer)))
}

func TestHostFunctions(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", "  tools:\n    container: { build: { functions: true }, memory: 128Mi }\n    health: { tcp: 8080, interval: 1s }\n")
	id := h.only().GetId()
	files := map[string]string{
		"index.js":         `export default () => new Response("home", { status: 201, headers: [["set-cookie", "a=1"], ["set-cookie", "b=2"]] });`,
		"hello.js":         "export default (request) => `hello ${new URL(request.url).searchParams.get(\"name\")}`;",
		"api/twice.ts":     `import { twice } from "../_lib/twice.ts"; export default async (request: Request): Promise<object> => ({ twice: twice(await request.json() as number) });`,
		"_lib/twice.ts":    `export const twice = (value: number): number => value * 2;`,
		"broken.js":        `export default () => { throw new Error("the inner reason"); };`,
		"number.js":        `export default 5;`,
		"quiet.js":         `export default () => { throw new Error("the reason behind a strange address"); };`,
		"user.js":          `export default () => String(process.getuid());`,
		"nothing.js":       `export default () => {};`,
		"echo.js":          `export default (request) => new Response(request.body);`,
		"hello.test.js":    `throw new Error("a test runs");`,
		"package.json":     `{"type": "module", "dependencies": {"escape-html": "1.0.3"}}`,
		"escape.js":        `import escape from "escape-html"; export default () => escape("<b>");`,
		"_private/note.js": `export default () => "private";`,
	}
	result, log, err := h.deploy(t.Context(), h.admin, id, "", packedFunctions(t, files))
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if state := h.finished(result.GetJobIds()[0], 3*time.Minute); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Fatalf("the deploy is %s: %v", state, h.only().GetStatus())
	}
	h.applyWorkloads("", "  tools:\n    container: { build: { functions: true }, memory: 128Mi }\n    health: { tcp: 8080, interval: 1s }\n    calls: [{ path: /user, port: 8080, schedule: \"* * * * *\" }, { path: /broken, port: 8080, schedule: \"* * * * *\" }]\n")
	large := strings.Repeat("0123456789", 100_000)
	for _, test := range []struct{ method, address, body, want string }{
		{"GET", "/", "", "201 cookie cookie home"},
		{"GET", "/hello?name=Mira", "", "200 hello Mira"},
		{"GET", "/hello/?name=Mira", "", "200 hello Mira"},
		{"POST", "/api/twice", "21", `200 {"twice":42}`},
		{"GET", "/user", "", "200 1000"},
		{"GET", "/nothing", "", "204"},
		{"GET", "/escape", "", "200 &lt;b&gt;"},
		{"GET", "/broken", "", "500 The function failed."},
		{"GET", "/number", "", "500 The function failed."},
		{"GET", "/%c/../quiet", "", "500 The function failed."},
		{"POST", "/broken", large, "500 The function failed."},
		{"GET", "/hello.test", "", "404 There is no such function."},
		{"GET", "/_private/note", "", "404 There is no such function."},
		{"GET", "/.firekeeper/server", "", "404 There is no such function."},
		{"GET", "/hello?name=again", "", "200 hello again"},
	} {
		if got := h.call(id, test.method, test.address, test.body); got != test.want {
			t.Errorf("%s %s: %.200q, want %q", test.method, test.address, got, test.want)
		}
	}
	if got := h.call(id, "POST", "/echo", large); !strings.Contains(got, large[:1000]) || len(got) < len(large) {
		t.Errorf("a large body came back with %d bytes", len(got))
	}
	lastProblem := func(index int) string {
		if calls := h.only().GetStatus().GetCalls(); len(calls) == 2 && calls[index].GetLast() != nil {
			return strings.TrimSpace("ended " + calls[index].GetLast().GetProblem())
		}
		return "no call yet"
	}
	h.waitUntil("both calls end", time.Now().Add(100*time.Second), func() bool { return lastProblem(0) == "ended" && lastProblem(1) == "ended it answered with status 500" })
	var output strings.Builder
	h.runtime.Logs(t.Context(), h.byWorkload()[id].RuntimeID, false, 100, &output, &output)
	if !strings.Contains(output.String(), "the inner reason") || !strings.Contains(output.String(), "the reason behind a strange address") || !strings.Contains(output.String(), "number.js has no function as its default export") {
		t.Errorf("the log does not say why: %s", output.String())
	}

	files["hello.js"] = "export default ( => 1;"
	if _, log, err := h.deploy(t.Context(), h.admin, id, "", packedFunctions(t, files)); err == nil || !strings.Contains(log, "hello.js") {
		t.Errorf("a function with a mistake: %v\n%s", err, log)
	}
	if _, log, err := h.deploy(t.Context(), h.admin, id, "", packedFunctions(t, map[string]string{"notes.txt": "x"})); err == nil || !strings.Contains(log, "has no function") {
		t.Errorf("a directory without a function: %v\n%s", err, log)
	}
}
