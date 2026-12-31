package controller

import "testing"

func TestPerformanceRanking(t *testing.T) {
	quiet := candidate{strategy: "performance", load: 2}
	busy := candidate{strategy: "performance", load: 6}
	busy.plan.freeBytes = 10 << 30
	if quiet.compare(busy) >= 0 {
		t.Error("preferred the busier host")
	}
	quiet.diskProblem = "nearly full"
	if quiet.compare(busy) <= 0 {
		t.Error("ignored disk pressure")
	}
}
