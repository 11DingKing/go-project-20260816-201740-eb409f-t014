package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"energyops/internal/domain"
	"energyops/internal/service"
	"energyops/internal/store"
)

func newTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st := store.New("")
	dispatch := service.New(st, nil, nil)
	inspect := service.NewInspectionService(dispatch, st,
		[]domain.Region{"zone-a"}, map[domain.Region][]string{"zone-a": {"insp-1"}}, 0)
	srv := NewServer(dispatch, inspect, st)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

func doJSON(t *testing.T, ts *httptest.Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, ts.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestAPI_GradeAlarmAndAssign(t *testing.T) {
	ts, _ := newTestServer(t)
	code, _ := doJSON(t, ts, "POST", "/api/cabins", map[string]any{"id": "cabin-x", "name": "1号舱", "region": "zone-a"})
	if code != http.StatusCreated {
		t.Fatalf("create cabin: %d", code)
	}
	code, alarm := doJSON(t, ts, "POST", "/api/alarms", map[string]any{
		"cabin_id": "cabin-x", "temperature": 55.0, "actor_id": "d1",
	})
	if code != http.StatusCreated || alarm["status"] != string(domain.StatusPending) {
		t.Fatalf("alarm: code=%d body=%v", code, alarm)
	}
	id, _ := alarm["id"].(string)
	code, graded := doJSON(t, ts, "POST", "/api/orders/"+id+"/grade", map[string]any{"level": 2, "actor_id": "d1"})
	if code != http.StatusOK || graded["status"] != string(domain.StatusGraded) {
		t.Fatalf("grade: code=%d body=%v", code, graded)
	}
	code, assigned := doJSON(t, ts, "POST", "/api/orders/"+id+"/assign", map[string]any{"inspector_id": "insp-1", "actor_id": "d1"})
	if code != http.StatusOK || assigned["status"] != string(domain.StatusAssigned) {
		t.Fatalf("assign: code=%d body=%v", code, assigned)
	}
}

func TestAPI_StartAutoSuspend(t *testing.T) {
	ts, _ := newTestServer(t)
	_, _ = doJSON(t, ts, "POST", "/api/cabins", map[string]any{"id": "cabin-x", "region": "zone-a"})
	_, alarm := doJSON(t, ts, "POST", "/api/alarms", map[string]any{"cabin_id": "cabin-x", "temperature": 55.0, "actor_id": "d1"})
	id, _ := alarm["id"].(string)
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/grade", map[string]any{"level": 2, "actor_id": "d1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/assign", map[string]any{"inspector_id": "insp-1", "actor_id": "d1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/verify", map[string]any{"actor_id": "insp-1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/window", map[string]any{"actor_id": "leader-1"})
	// Put the cabin into off-grid supply.
	_, _ = doJSON(t, ts, "POST", "/api/cabins/cabin-x/status", map[string]any{"status": "off_grid_supply"})
	code, started := doJSON(t, ts, "POST", "/api/orders/"+id+"/start", map[string]any{"actor_id": "leader-1"})
	if code != http.StatusOK || started["status"] != string(domain.StatusSuspended) {
		t.Fatalf("start should auto-suspend, code=%d body=%v", code, started)
	}
}

func TestAPI_HighRiskSignFlow(t *testing.T) {
	ts, _ := newTestServer(t)
	_, _ = doJSON(t, ts, "POST", "/api/cabins", map[string]any{"id": "cabin-x", "region": "zone-a"})
	_, alarm := doJSON(t, ts, "POST", "/api/alarms", map[string]any{
		"cabin_id": "cabin-x", "temperature": 62.0, "high_risk": true, "actor_id": "d1",
	})
	id, _ := alarm["id"].(string)
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/grade", map[string]any{"level": 3, "actor_id": "d1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/assign", map[string]any{"inspector_id": "insp-1", "actor_id": "d1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/verify", map[string]any{"actor_id": "insp-1"})
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/window", map[string]any{"actor_id": "leader-1"})
	// Cannot start before dual signature.
	code, _ := doJSON(t, ts, "POST", "/api/orders/"+id+"/start", map[string]any{"actor_id": "leader-1"})
	if code != http.StatusConflict {
		t.Fatalf("start without signature: expected 409, got %d", code)
	}
	_, _ = doJSON(t, ts, "POST", "/api/orders/"+id+"/sign", map[string]any{"role": "dispatcher", "actor_id": "disp-1"})
	_, signed := doJSON(t, ts, "POST", "/api/orders/"+id+"/sign", map[string]any{"role": "engineer", "actor_id": "eng-1"})
	if signed["status"] != string(domain.StatusSigned) {
		t.Fatalf("expected signed, got %v", signed)
	}
	code, started := doJSON(t, ts, "POST", "/api/orders/"+id+"/start", map[string]any{"actor_id": "leader-1"})
	if code != http.StatusOK || started["status"] != string(domain.StatusInProgress) {
		t.Fatalf("start after signature: code=%d body=%v", code, started)
	}
}
