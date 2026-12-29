package libvirt

import (
	"encoding/binary"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// TestImageProblem covers images that could read files of the host.
func TestImageProblem(t *testing.T) {
	image := func(change func([]byte)) []byte {
		header := make([]byte, imageHeaderBytes)
		copy(header, "QFI\xfb")
		binary.BigEndian.PutUint32(header[4:], 3)
		change(header)
		return header
	}
	for name, test := range map[string]struct {
		header []byte
		want   string
	}{
		"good":          {image(func([]byte) {}), ""},
		"web page":      {[]byte("<!doctype html>" + strings.Repeat(" ", imageHeaderBytes)), "not in the format"},
		"backing file":  {image(func(header []byte) { binary.BigEndian.PutUint64(header[8:], 512) }), "needs another file"},
		"external data": {image(func(header []byte) { header[79] = 4 }), "keeps its data in another file"},
	} {
		if problem := imageProblem(test.header); (problem == "") != (test.want == "") || !strings.Contains(problem, test.want) {
			t.Errorf("%s: %q", name, problem)
		}
	}
}

func TestDefinitionHasTheMark(t *testing.T) {
	intent := model.Intent{WorkloadID: "f17e0000-0000-4000-8000-000000000001", Stack: "home", Name: "lab", VM: &model.VM{New: &model.NewVM{CPUs: 1}}}
	text, err := xml.Marshal(definitionOf(runtime.VMRequest{Intent: intent}, "/disk", "/base", "/seed"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `<metadata><vm xmlns="` + metadataSpace + `" definition="` + intent.VM.New.Definition() + `"></vm></metadata>`; !strings.Contains(string(text), want) {
		t.Errorf("%s\ndoes not contain %s", text, want)
	}
	// Without an end of the chain, QEMU would open each file that the image names.
	if want := `<backingStore type="file"><format type="qcow2"></format><source file="/base"></source><backingStore></backingStore></backingStore>`; !strings.Contains(string(text), want) {
		t.Errorf("%s\ndoes not contain %s", text, want)
	}
}
