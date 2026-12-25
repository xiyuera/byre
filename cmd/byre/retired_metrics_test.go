package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/backend/backendtest"
	"github.com/xiyuera/byre/internal/lease"
)

type metricsLeaseStore struct{ rows []lease.StoredBinding }

func (s metricsLeaseStore) Put(ctx context.Context, b lease.StoredBinding) error { return nil }
func (s metricsLeaseStore) Delete(ctx context.Context, identity string) error    { return nil }
func (s metricsLeaseStore) List(ctx context.Context) ([]lease.StoredBinding, error) {
	return s.rows, nil
}
func (s metricsLeaseStore) Touch(ctx context.Context, identity string, at time.Time) error {
	return nil
}

func TestMetricsExposeUnmanagedStoreRows(t *testing.T) {
	ctx := context.Background()
	drv, _ := backendtest.NewWorkloadDriver(t, "lab", "instances")
	m, err := lease.New(6*time.Minute, time.Minute, map[string]backend.Backend{"lab": drv})
	if err != nil {
		t.Fatalf("lease.New: %v", err)
	}
	m.SetAllowedIdentities([]string{"alice"})
	acq, err := m.Acquire(ctx, "alice", "lab")
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	m.SetStore(metricsLeaseStore{rows: []lease.StoredBinding{
		{Identity: "alice", Backend: "lab", Instance: acq.Instance.ID},
		{Identity: "removed-agent", Backend: "lab", Instance: "orphan-1"},
		{Identity: "neighbor-agent", Backend: "lab", Instance: "foreign-1"},
	}})
	if _, err := m.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	rec := httptest.NewRecorder()
	metricsHandler(m, map[string]backend.Backend{"lab": drv}, stubUnreachable{}, nil).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		"# HELP byre_store_rows_unmanaged ",
		"# TYPE byre_store_rows_unmanaged gauge",
		"\nbyre_store_rows_unmanaged 2\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics body missing %q\n%s", want, body)
		}
	}
}
