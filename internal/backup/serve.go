package backup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maximumResultBytes covers a long list of backups.
const maximumResultBytes = 4 << 20

// Agent is what a helper can ask its agent for.
type Agent struct {
	// Dump writes the output of the dump command of a workload.
	Dump func(ctx context.Context, workload string, output io.Writer) error
	// Freeze returns when no container writes to the volumes. Thaw lets them continue.
	Freeze func(ctx context.Context) error
	Thaw   func(ctx context.Context) error
	// Snapshot opens the newest encrypted snapshot of the controller. It returns nil when there is none.
	Snapshot func() (io.ReadCloser, error)
	// File receives the content of the file of a ReadJob.
	File io.Writer
	// Blobs keeps the repository, when it is in a directory of a node.
	Blobs http.Handler
}

// Do runs one job. It listens in the directory, which start gives to the helper. Start returns when the helper ends.
func Do(ctx context.Context, directory string, job Job, agent Agent, start func(context.Context) error) (Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	path := filepath.Join(directory, socketName)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return Result{}, err
	}
	work := &work{Agent: agent, job: job, ended: ctx.Done()}
	server := http.Server{Handler: work.routes(), ReadHeaderTimeout: 10 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	err = start(ctx)
	work.mutex.Lock()
	defer work.mutex.Unlock()
	switch {
	case work.failed != nil:
		return work.result, work.failed
	case work.done && work.result.Error != "":
		return work.result, errors.New(work.result.Error)
	case work.done:
		return work.result, nil
	case err == nil:
		err = errors.New("the helper ended without a result")
	}
	return Result{}, err
}

// work is the state of one job on the side of the agent.
type work struct {
	Agent
	job   Job
	ended <-chan struct{}

	mutex  sync.Mutex
	result Result
	done   bool
	// failed is an error on this side. It explains more than the one that the helper sees.
	failed error
}

func (w *work) routes() http.Handler {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /job", w.sendJob)
	routes.HandleFunc("GET /dumps/{workload}", w.sendDump)
	routes.HandleFunc("POST /freeze", w.step(w.Freeze))
	routes.HandleFunc("POST /thaw", w.step(w.Thaw))
	routes.HandleFunc("GET /snapshot", w.sendSnapshot)
	routes.HandleFunc("POST /file", w.takeFile)
	routes.HandleFunc("POST /result", w.takeResult)
	if w.Blobs != nil {
		routes.Handle(blobsPath, w.Blobs)
	}
	return routes
}

// sendJob keeps the response open, so the helper notices the end of the agent.
func (w *work) sendJob(writer http.ResponseWriter, request *http.Request) {
	if err := json.NewEncoder(writer).Encode(w.job); err != nil {
		return
	}
	http.NewResponseController(writer).Flush()
	select {
	case <-request.Context().Done():
	case <-w.ended:
	}
}

func (w *work) sendDump(writer http.ResponseWriter, request *http.Request) {
	// Without a header, the client of the helper would ask again, and the command would run twice.
	http.NewResponseController(writer).Flush()
	if err := w.Dump(request.Context(), request.PathValue("workload"), writer); err != nil {
		w.fail(err)
		// The helper must see a broken stream and not a short dump.
		panic(http.ErrAbortHandler)
	}
}

func (w *work) sendSnapshot(writer http.ResponseWriter, request *http.Request) {
	snapshot, err := w.Snapshot()
	switch {
	case err != nil:
		w.fail(err)
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	case snapshot == nil:
		http.NotFound(writer, request)
		return
	}
	defer snapshot.Close()
	if _, err := io.Copy(writer, snapshot); err != nil {
		w.fail(err)
		panic(http.ErrAbortHandler)
	}
}

func (w *work) takeFile(writer http.ResponseWriter, request *http.Request) {
	if _, err := io.Copy(w.File, request.Body); err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
	}
}

func (w *work) step(run func(context.Context) error) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if err := run(request.Context()); err != nil {
			w.fail(err)
			http.Error(writer, err.Error(), http.StatusInternalServerError)
		}
	}
}

func (w *work) fail(err error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.failed == nil {
		w.failed = err
	}
}

func (w *work) takeResult(writer http.ResponseWriter, request *http.Request) {
	var result Result
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, maximumResultBytes)).Decode(&result); err != nil {
		http.Error(writer, err.Error(), http.StatusBadRequest)
		return
	}
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.result, w.done = result, true
}
