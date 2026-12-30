package main

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestSetupSelection(t *testing.T) {
	for _, tc := range []struct {
		keys []tea.KeyPressMsg
		want int
		done bool
	}{
		{[]tea.KeyPressMsg{press("enter")}, 0, true},
		{[]tea.KeyPressMsg{{Code: tea.KeyUp}, press("enter")}, 3, true},
		{[]tea.KeyPressMsg{press("2"), {Code: tea.KeyDown}, press("enter")}, 2, true},
		{[]tea.KeyPressMsg{press("2"), press("9"), press("enter")}, 1, true},
		{[]tea.KeyPressMsg{press("2"), press("ctrl+c")}, 1, false},
		{[]tea.KeyPressMsg{{Code: tea.KeyEsc}}, 0, false},
	} {
		var m tea.Model = setupMenu{options: []string{"both", "controller", "agent", "cli"}}
		for _, key := range tc.keys {
			m, _ = m.Update(key)
		}
		result := m.(setupMenu)
		if result.selected != tc.want || result.done != tc.done || result.canceled == tc.done {
			t.Fatalf("%v: %+v", tc.keys, result)
		}
	}
}
