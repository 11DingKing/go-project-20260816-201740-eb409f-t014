package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"energyops/internal/domain"
	"energyops/internal/service"
	"energyops/internal/state"
)

// --- shared helpers ---

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	writeJSON(w, statusForErr(err), map[string]string{"error": err.Error()})
}

func statusForErr(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, service.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, state.ErrInvalidTransition), errors.Is(err, state.ErrGuardFailed):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// --- cabins ---

type createCabinReq struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region string `json:"region"`
}

func (s *Server) handleCreateCabin(w http.ResponseWriter, r *http.Request) {
	var req createCabinReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if req.ID == "" {
		writeError(w, errors.New("id required"))
		return
	}
	c := &domain.BatteryCabin{
		ID:     req.ID,
		Name:   req.Name,
		Region: domain.Region(req.Region),
		Status: domain.CabinOnline,
	}
	if err := s.store.SaveCabin(c); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleListCabins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.ListCabins())
}

type cabinStatusReq struct {
	Status       string `json:"status"`
	OffGridSince string `json:"off_grid_since"`
}

func (s *Server) handleSetCabinStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, ok := s.store.GetCabin(id)
	if !ok {
		writeError(w, service.ErrNotFound)
		return
	}
	var req cabinStatusReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	c.Status = domain.CabinStatus(req.Status)
	if req.OffGridSince != "" {
		if t, err := time.Parse(time.RFC3339, req.OffGridSince); err == nil {
			c.OffGridSince = t
		}
	}
	if err := s.store.SaveCabin(c); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// --- alarms ---

type reportAlarmReq struct {
	CabinID  string  `json:"cabin_id"`
	Temp     float64 `json:"temperature"`
	HighRisk bool    `json:"high_risk"`
	ActorID  string  `json:"actor_id"`
}

func (s *Server) handleReportAlarm(w http.ResponseWriter, r *http.Request) {
	var req reportAlarmReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	o, err := s.dispatch.ReportAlarm(req.CabinID, req.Temp, req.HighRisk, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

// --- orders ---

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.ListOrders())
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	o, ok := s.store.GetOrder(id)
	if !ok {
		writeError(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

type gradeReq struct {
	Level   int    `json:"level"`
	ActorID string `json:"actor_id"`
}

func (s *Server) handleGrade(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req gradeReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	o, err := s.dispatch.Grade(id, domain.FaultLevel(req.Level), req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

type assignReq struct {
	InspectorID string `json:"inspector_id"`
	ActorID     string `json:"actor_id"`
}

func (s *Server) handleAssign(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req assignReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	o, err := s.dispatch.Assign(id, req.InspectorID, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

type verifyReq struct {
	ActorID      string             `json:"actor_id"`
	Photos       []string           `json:"photos"`
	Measurements map[string]float64 `json:"measurements"`
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req verifyReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	o, err := s.dispatch.Verify(id, req.ActorID, req.Photos, req.Measurements)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

type actorReq struct {
	ActorID string `json:"actor_id"`
}

func (s *Server) handleLockWindow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.LockWindow(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

type signReq struct {
	Role    string `json:"role"`
	ActorID string `json:"actor_id"`
}

func (s *Server) handleSign(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req signReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	o, err := s.dispatch.AddSignature(id, domain.Role(req.Role), req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.Start(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.Interrupt(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.Rollback(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleComplete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.Complete(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req actorReq
	_ = decode(r, &req)
	o, err := s.dispatch.Cancel(id, req.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

// --- reservations & inspection ---

type reservationReq struct {
	CabinID string `json:"cabin_id"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Type    string `json:"type"`
}

func (s *Server) handleAddReservation(w http.ResponseWriter, r *http.Request) {
	var req reservationReq
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	start, err := time.Parse(time.RFC3339, req.Start)
	if err != nil {
		writeError(w, err)
		return
	}
	end, err := time.Parse(time.RFC3339, req.End)
	if err != nil {
		writeError(w, err)
		return
	}
	rsv := domain.WindowReservation{
		CabinID: req.CabinID,
		Start:   start,
		End:     end,
		Type:    domain.ReservationType(req.Type),
	}
	s.store.AddReservation(rsv)
	writeJSON(w, http.StatusCreated, rsv)
}

func (s *Server) handleRotate(w http.ResponseWriter, r *http.Request) {
	orders, err := s.inspect.Rotate()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orders)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
