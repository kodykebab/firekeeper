package container

import "testing"

func TestMainProcess(t *testing.T) {
	for metadata, want := range map[string]string{
		"[[processes]]\n  type = \"worker\"\n  command = [\"a\"]\n\n[[processes]]\n  type = \"web\"\n": "web",
		"[[processes]]\n  type = \"task\"\n\n[[processes]]\n  type = \"other\"\n":                      "task",
		"[[buildpacks]]\n  id = \"a\"\n": "",
	} {
		if got, err := processIn([]byte(metadata)); got != want || (err != nil) != (want == "") {
			t.Errorf("the main process of %q is %q, %v", metadata, got, err)
		}
	}
}
