// Package httpapi exposes the dispatch, inspection and acceptance workflows over
// a JSON HTTP API on port 51914.
package httpapi

import (
	"net/http"

	"energyops/internal/service"
	"energyops/internal/store"
)

// Server wires HTTP routes to the application services.
type Server struct {
	dispatch *service.DispatchService
	inspect  *service.InspectionService
	store    *store.Store
	mux      *http.ServeMux
}

// NewServer builds a Server with all routes registered.
func NewServer(dispatch *service.DispatchService, inspect *service.InspectionService, st *store.Store) *Server {
	s := &Server{dispatch: dispatch, inspect: inspect, store: st}
	s.routes()
	return s
}

func (s *Server) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", s.handleHealth)

	m.HandleFunc("POST /api/cabins", s.handleCreateCabin)
	m.HandleFunc("GET /api/cabins", s.handleListCabins)
	m.HandleFunc("POST /api/cabins/{id}/status", s.handleSetCabinStatus)

	m.HandleFunc("POST /api/alarms", s.handleReportAlarm)

	m.HandleFunc("GET /api/orders", s.handleListOrders)
	m.HandleFunc("GET /api/orders/{id}", s.handleGetOrder)
	m.HandleFunc("POST /api/orders/{id}/grade", s.handleGrade)
	m.HandleFunc("POST /api/orders/{id}/assign", s.handleAssign)
	m.HandleFunc("POST /api/orders/{id}/verify", s.handleVerify)
	m.HandleFunc("POST /api/orders/{id}/window", s.handleLockWindow)
	m.HandleFunc("POST /api/orders/{id}/sign", s.handleSign)
	m.HandleFunc("POST /api/orders/{id}/start", s.handleStart)
	m.HandleFunc("POST /api/orders/{id}/interrupt", s.handleInterrupt)
	m.HandleFunc("POST /api/orders/{id}/rollback", s.handleRollback)
	m.HandleFunc("POST /api/orders/{id}/complete", s.handleComplete)
	m.HandleFunc("POST /api/orders/{id}/cancel", s.handleCancel)

	m.HandleFunc("POST /api/reservations", s.handleAddReservation)
	m.HandleFunc("POST /api/inspections/rotate", s.handleRotate)
	s.mux = m
}

// Handler returns the configured mux (useful for httptest).
func (s *Server) Handler() http.Handler { return s.mux }

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe(addr string) error {
	return http.ListenAndServe(addr, s.mux)
}
