package observe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
)

const (
	gpuTimeout   = 3 * time.Second
	vendorNVIDIA = "0x10de"
	vendorAMD    = "0x1002"
)

// gpus reads graphics cards. NVIDIA needs a program, and AMD has files.
type gpus struct {
	// query returns the output of nvidia-smi. It is nil without that program.
	query func(context.Context) (string, error)
}

func newGPUs() gpus {
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return gpus{}
	}
	return gpus{query: func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, gpuTimeout)
		defer cancel()
		output, err := exec.CommandContext(ctx, path,
			"--query-gpu=index,utilization.gpu,memory.used,temperature.gpu,power.draw", "--format=csv,noheader,nounits").Output()
		return string(output), err
	}}
}

// read adds the values of each card. A card that sleeps is not woken for a sample.
func (g gpus) read(ctx context.Context, h host, set metrics.Set) {
	cards, err := filepath.Glob(filepath.Join(h.root, "/sys/class/drm/card*/device/vendor"))
	if err != nil {
		return
	}
	askNVIDIA, asleep := false, false
	for _, path := range cards {
		directory, err := filepath.Rel(h.root, filepath.Dir(path))
		if err != nil {
			continue
		}
		card := filepath.Base(filepath.Dir(directory))
		if strings.Contains(card, "-") {
			continue // a connector of a card, such as card0-DP-1
		}
		vendor, _ := h.read(directory + "/vendor")
		state, _ := h.read(directory + "/power/runtime_status")
		suspended := strings.TrimSpace(state) == "suspended"
		switch strings.TrimSpace(vendor) {
		case vendorNVIDIA:
			askNVIDIA, asleep = true, asleep || suspended
		case vendorAMD:
			if suspended {
				sleeping(set, card)
			} else {
				h.amd(set, directory, card)
			}
		}
	}
	switch {
	case !askNVIDIA || g.query == nil:
	case asleep:
		sleeping(set, "nvidia")
	default:
		g.nvidia(ctx, set)
	}
}

func sleeping(set metrics.Set, card string) {
	for _, name := range []string{"gpu.use:", "gpu.memory:", "gpu.temperature:", "gpu.power:"} {
		set[name+card] = metrics.Missing(metrics.GapAsleep)
	}
}

func (h host) amd(set metrics.Set, directory, card string) {
	add := func(name, path string, scale float64) {
		if value, found := h.number(path); found {
			set[name+":"+card] = metrics.Value(value * scale)
		}
	}
	add("gpu.use", directory+"/gpu_busy_percent", 1)
	add("gpu.memory", directory+"/mem_info_vram_used", 1)
	monitors, err := os.ReadDir(filepath.Join(h.root, directory, "hwmon"))
	if err != nil {
		return
	}
	for _, monitor := range monitors {
		add("gpu.temperature", directory+"/hwmon/"+monitor.Name()+"/temp1_input", 1e-3)
		add("gpu.power", directory+"/hwmon/"+monitor.Name()+"/power1_average", 1e-6)
	}
}

func (g gpus) nvidia(ctx context.Context, set metrics.Set) {
	output, err := g.query(ctx)
	if err != nil {
		set["gpu.use:nvidia"] = metrics.Missing(metrics.GapReadFailed)
		return
	}
	for line := range strings.Lines(output) {
		fields := strings.Split(strings.TrimSpace(line), ", ")
		if len(fields) != 5 {
			continue
		}
		for index, name := range []string{"gpu.use:", "gpu.memory:", "gpu.temperature:", "gpu.power:"} {
			value, err := strconv.ParseFloat(fields[index+1], 64)
			if name == "gpu.memory:" {
				value *= 1 << 20
			}
			reading := metrics.Value(value)
			if err != nil {
				reading = metrics.Missing(metrics.GapNotSupported) // the program prints [N/A]
			}
			set[name+"nvidia"+fields[0]] = reading
		}
	}
}
