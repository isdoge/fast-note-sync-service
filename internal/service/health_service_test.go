package service

import (
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func TestHealthServiceCleanAndUncleanShutdown(t *testing.T) {
	dir := t.TempDir()

	// First run: clean start and clean shutdown
	svc1 := NewHealthService(dir, "3.9.8", "abc123", zap.NewNop())
	if err := svc1.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	snap := svc1.Snapshot()
	if snap.Status != "healthy" || !snap.Available || len(snap.Events) != 0 {
		t.Fatalf("expected clean healthy snapshot, got %+v", snap)
	}
	if err := svc1.MarkCleanShutdown(); err != nil {
		t.Fatalf("MarkCleanShutdown failed: %v", err)
	}

	// Second run: starts clean, then crashes (no MarkCleanShutdown)
	svc2 := NewHealthService(dir, "3.9.8", "abc123", zap.NewNop())
	if err := svc2.Start(); err != nil {
		t.Fatalf("second Start failed: %v", err)
	}
	if snap2 := svc2.Snapshot(); snap2.Status != "healthy" || len(snap2.Events) != 0 {
		t.Fatalf("expected healthy after previous clean shutdown, got %+v", snap2)
	}

	// Third run: detects unclean_shutdown from svc2
	svc3 := NewHealthService(dir, "3.9.8", "abc123", zap.NewNop())
	if err := svc3.Start(); err != nil {
		t.Fatalf("third Start failed: %v", err)
	}
	snap3 := svc3.Snapshot()
	if snap3.Status != "risk" || len(snap3.Events) != 1 || snap3.Events[0].Type != "unclean_shutdown" {
		t.Fatalf("expected risk with unclean_shutdown event, got %+v", snap3)
	}

	// Corrupted state file produces health_state_corrupt risk event
	if err := os.WriteFile(filepath.Join(dir, healthStateFileName), []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write corrupt state failed: %v", err)
	}
	svc4 := NewHealthService(dir, "3.9.8", "abc123", zap.NewNop())
	if err := svc4.Start(); err != nil {
		t.Fatalf("fourth Start failed: %v", err)
	}
	snap4 := svc4.Snapshot()
	if snap4.Status != "risk" || len(snap4.Events) == 0 || snap4.Events[0].Type != "health_state_corrupt" {
		t.Fatalf("expected health_state_corrupt risk, got %+v", snap4)
	}
}
