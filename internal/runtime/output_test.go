package runtime

import (
	"strings"
	"testing"
)

func TestLastText(t *testing.T) {
	var text LastText
	for _, part := range []string{"wrong", strings.Repeat("a", 3000), "the end"} {
		if written, err := text.Write([]byte(part)); written != len(part) || err != nil || text.Len() > maximumLastText || !strings.HasSuffix(text.String(), part[max(0, len(part)-maximumLastText):]) {
			t.Errorf("%d bytes written, %v, %d kept", written, err, text.Len())
		}
	}
}
