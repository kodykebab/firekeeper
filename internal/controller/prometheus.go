package controller

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/remote"
)

const (
	scrapeTimeout = 8 * time.Second // Prometheus gives up after 10 seconds
	scrapeWindow  = 40 * time.Second
)

// unitSuffixes by unit. A metric with another unit makes no sense as a single sample.
var unitSuffixes = map[string]string{
	"percent": "_percent", "bytes": "_bytes", "bytes/s": "_bytes_per_second", "operations/s": "_per_second",
	"ratio": "_ratio", "celsius": "_celsius", "watts": "_watts", "count": "", "processes": "",
}

// servePrometheus answers a scrape with the last sample of each node and workload.
func (g guard) servePrometheus(writer http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), scrapeTimeout)
	defer cancel()
	ctx, err := g.authorize(ctx, remote.PrometheusPath)
	var scraped scrape
	if err == nil {
		scraped, err = g.scrape(ctx)
	}
	switch err = g.publicError(remote.PrometheusPath, err); connect.CodeOf(err) {
	case connect.CodeUnauthenticated:
		http.Error(writer, err.Error(), http.StatusUnauthorized)
	case connect.CodePermissionDenied:
		http.Error(writer, err.Error(), http.StatusForbidden)
	default:
		if err != nil {
			http.Error(writer, err.Error(), http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = writer.Write(scraped.text())
	}
}

func (g guard) scrape(ctx context.Context) (scrape, error) {
	result := scrape{}
	nodes, err := nodeService{Controller: g.Controller}.List(ctx, connect.NewRequest(&pb.NodeServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	for _, node := range nodes.Msg.GetNodes() {
		state := strings.ToLower(strings.TrimPrefix(node.GetConnectivity().String(), "CONNECTIVITY_"))
		result.add("firekeeper_node_state", 1, "node", node.GetName(), "state", state)
		samples, err := metricsService{g.Controller}.Query(ctx, connect.NewRequest(&pb.QueryRequest{
			Node: node.GetId(), WithWorkloads: true, Resolution: pb.Resolution_RESOLUTION_TEN_SECONDS, From: timestamppb.New(time.Now().Add(-scrapeWindow)),
		}))
		if err != nil {
			return nil, err
		}
		for _, series := range samples.Msg.GetSeries() {
			result.addLast(series)
		}
	}
	workloads, err := workloadService{Controller: g.Controller}.List(ctx, connect.NewRequest(&pb.WorkloadServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	for _, workload := range workloads.Msg.GetWorkloads() {
		state := strings.ToLower(strings.TrimPrefix(workload.GetSummary().String(), "SUMMARY_"))
		result.add("firekeeper_workload_state", 1, "node", workload.GetNode(), "workload", workload.GetStack()+"/"+workload.GetName(), "id", workload.GetId(), "state", state)
	}
	return result, nil
}

// scrape holds the lines of each metric, because the format wants them together.
type scrape map[string][]string

// addLast leaves out a value that is missing now. Prometheus then shows a gap and no old value.
func (s scrape) addLast(series *pb.Series) {
	points := series.GetPoints()
	suffix, known := unitSuffixes[series.GetUnit()]
	if !known || len(points) == 0 || points[len(points)-1].Value == nil {
		return
	}
	name, device, hasDevice := strings.Cut(series.GetMetric(), ":")
	kind, labels := "node_", []string{"node", series.GetNode()}
	if series.GetWorkloadId() != "" {
		kind, labels = "workload_", append(labels, "workload", series.GetWorkload(), "id", series.GetWorkloadId())
	}
	if hasDevice {
		labels = append(labels, "device", device)
	}
	s.add("firekeeper_"+kind+strings.ReplaceAll(name, ".", "_")+suffix, points[len(points)-1].GetValue(), labels...)
}

var labelEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// add takes the labels as pairs of name and value.
func (s scrape) add(name string, value float64, labels ...string) {
	var pairs []string
	for pair := range slices.Chunk(labels, 2) {
		pairs = append(pairs, pair[0]+`="`+labelEscapes.Replace(pair[1])+`"`)
	}
	s[name] = append(s[name], name+"{"+strings.Join(pairs, ",")+"} "+strconv.FormatFloat(value, 'g', -1, 64))
}

func (s scrape) text() []byte {
	var text bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(s)) {
		fmt.Fprintf(&text, "# TYPE %s gauge\n%s\n", name, strings.Join(s[name], "\n"))
	}
	return text.Bytes()
}
