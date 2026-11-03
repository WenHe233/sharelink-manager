package main

import (
	"github.com/WenHe233/sharelink-manager/internal/library"
	"testing"
	"time"
)

func TestInitialSnapshotWaitsForDatabase(t *testing.T) {
	a := &App{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := a.GetSnapshot(); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("snapshot returned before initialization: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	service, err := library.NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	a.service = service
	close(a.ready)
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot did not resume after initialization")
	}
}
