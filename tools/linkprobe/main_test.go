package main

import (
	"testing"
	"time"
)

func TestSummarizePhase(t *testing.T) {
	t0 := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	stats := []Stat{
		{TS: at(1), Sent: 20, Received: 20, RTTp50ms: 1},
		{TS: at(2), Sent: 20, Received: 10, RTTp50ms: 3},
		{TS: at(3), Sent: 20, Received: 0, SendErrors: 20},
		{TS: at(4), Sent: 20, Received: 0},
		{TS: at(5), Sent: 20, Received: 5, RTTp50ms: 2},
	}

	all := summarizePhase(Phase{Start: at(0), End: at(5)}, stats)
	if all.sent != 100 || all.received != 35 || all.sendErrors != 20 {
		t.Fatalf("totals: %+v", all)
	}
	if got := all.delivery(); got != "35%" {
		t.Fatalf("delivery %q, want 35%%", got)
	}
	if all.firstEcho != "≤ 1 s" || all.medianRTT != "2.0 ms" {
		t.Fatalf("firstEcho %q medianRTT %q", all.firstEcho, all.medianRTT)
	}

	cut := summarizePhase(Phase{Start: at(2), End: at(4)}, stats)
	if cut.received != 0 || cut.firstEcho != "none" || cut.delivery() != "0%" {
		t.Fatalf("cut phase: %+v", cut)
	}

	recovered := summarizePhase(Phase{Start: at(4), End: at(5)}, stats)
	if recovered.firstEcho != "≤ 1 s" {
		t.Fatalf("recovery: %+v", recovered)
	}
}
