package metrics

import (
	"bytes"
	"compress/flate"
	"math"
	"reflect"
	"testing"
)

func TestFramesSurviveTheTrip(t *testing.T) {
	want := Frame{
		Node: {"cpu.user": Value(12.5), "disk.free:/srv": Value(3e12), "pressure.io": Missing(GapNotSupported)},
		"w":  {"memory.used": Value(0)},
	}
	content, err := want.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decode(content); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestVolumeHistoryDoesNotDisplaceHostMetrics(t *testing.T) {
	frame := Frame{Directories: {"key": Value(1)}}
	for i := range maximumTargets {
		frame[string(rune('a'+i))] = Set{"memory.used": Value(100)}
	}
	content, err := frame.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(content)
	if err != nil || len(got) != maximumTargets || got[Directories] != nil || frame[Directories] == nil {
		t.Fatalf("targets %d, %v", len(got), err)
	}
}

func TestDecodeRefusesHostileFrames(t *testing.T) {
	var bomb bytes.Buffer
	writer, _ := flate.NewWriter(&bomb, flate.BestCompression)
	writer.Write([]byte(`{"":{"`))
	writer.Write(bytes.Repeat([]byte("a"), 64<<20))
	writer.Close()
	many := Frame{}
	for index := range 300 {
		many[string(rune('a'+index))] = Set{}
	}
	large, err := many.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"garbage": {1, 2, 3}, "bomb": bomb.Bytes(), "too many targets": large, "nothing": nil} {
		if frame, err := Decode(content); err == nil {
			t.Errorf("%s was accepted: %d targets", name, len(frame))
		}
	}
}

// TestAverageNeverInventsZero checks that missing samples stay missing.
func TestAverageNeverInventsZero(t *testing.T) {
	var average Average
	average.Add(Frame{"w": {"a": Value(10), "b": Missing(GapNewBaseline), "memory.peak": Value(5), "never": Missing(GapNotSupported)}})
	average.Add(Frame{"w": {"a": Value(20), "b": Value(8), "memory.peak": Value(9), "never": Missing(GapNotSupported)}})
	want := Set{"a": Value(15), "b": Value(8), "memory.peak": Value(9), "never": Missing(GapNotSupported)}
	if got := average.Frame()["w"]; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if got := Value(math.NaN()); got.Gap == GapNone {
		t.Error("NaN is a value")
	}
}
