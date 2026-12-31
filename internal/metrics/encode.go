package metrics

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
)

// Limits of one frame. They bound what a faulty agent can make the controller store.
const (
	maximumTargets = 256
	maximumNames   = 256
	maximumSize    = 2 << 20
	maximumEncoded = 128 << 10
)

// Encode returns the frame as compressed JSON.
func (f Frame) Encode() ([]byte, error) {
	// Optional usage history must not crowd regular metrics out of a minute or hour.
	if len(f) > maximumTargets || len(f[Directories]) > maximumNames {
		f = maps.Clone(f)
		delete(f, Directories)
	}
	var buffer bytes.Buffer
	writer, err := flate.NewWriter(&buffer, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(json.NewEncoder(writer).Encode(f), writer.Close()); err != nil {
		return nil, err
	}
	if buffer.Len() > maximumEncoded {
		if _, ok := f[Directories]; ok {
			f = maps.Clone(f)
			delete(f, Directories)
			return f.Encode()
		}
		return nil, fmt.Errorf("the metrics need %d KiB, and the limit is %d KiB", buffer.Len()>>10, maximumEncoded>>10)
	}
	return buffer.Bytes(), nil
}

// Decode reads the result of Encode and checks its limits.
func Decode(content []byte) (Frame, error) {
	if len(content) > maximumEncoded {
		return nil, errors.New("the metrics are too large")
	}
	reader := flate.NewReader(bytes.NewReader(content))
	defer reader.Close()
	limited := &io.LimitedReader{R: reader, N: maximumSize}
	var frame Frame
	if err := json.NewDecoder(limited).Decode(&frame); err != nil {
		return nil, fmt.Errorf("the metrics are damaged: %w", err)
	}
	if len(frame) > maximumTargets {
		return nil, errors.New("the metrics have too many targets")
	}
	for target, set := range frame {
		if len(target) > 100 || len(set) > maximumNames {
			return nil, errors.New("a target has too many metrics")
		}
		for name, reading := range set {
			if len(name) > 200 || len(reading.Gap) > 40 || math.IsInf(reading.Value, 0) {
				return nil, errors.New("a metric is not valid")
			}
		}
	}
	return frame, nil
}
