package model

import "testing"

func TestIsolated(t *testing.T) {
	route := &Route{Host: "notes.local", Port: 80}
	for name, test := range map[string]struct {
		intent Intent
		want   bool
	}{
		"plain container":    {Intent{Container: &Container{}}, false},
		"build":              {Intent{Container: &Container{Build: &Build{}}}, true},
		"route":              {Intent{Container: &Container{}, Route: route}, true},
		"route with lan":     {Intent{Container: &Container{LAN: true}, Route: route}, false},
		"build with lan":     {Intent{Container: &Container{Build: &Build{}, LAN: true}}, false},
		"public stack":       {Intent{Container: &Container{Isolate: true}}, true},
		"route to a machine": {Intent{VM: &VM{}, Route: route}, false},
	} {
		if got := test.intent.Isolated(); got != test.want {
			t.Errorf("%s: isolated is %t", name, got)
		}
	}
}
