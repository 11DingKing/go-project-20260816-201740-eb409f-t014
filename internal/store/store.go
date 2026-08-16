// Package store provides the persistence layer for work orders, battery cabins
// and window reservations. The default implementation is an in-memory store
// that snapshots to a JSON file on every mutation, supporting crash recovery.
package store

import (
	"encoding/json"
	"errors"
	"os"
	"sync"

	"energyops/internal/domain"
)

var ErrNilEntity = errors.New("nil entity")

type snapshot struct {
	Orders       []*domain.WorkOrder
	Cabins       []*domain.BatteryCabin
	Reservations []domain.WindowReservation
}

// Store is a concurrency-safe persistence facade with optional JSON snapshots.
type Store struct {
	mu           sync.Mutex
	orders       map[string]*domain.WorkOrder
	cabins       map[string]*domain.BatteryCabin
	reservations []domain.WindowReservation
	path         string
}

// New creates a store. If path is non-empty and the file exists, state is loaded
// from it; subsequent mutations write through to the same file.
func New(path string) *Store {
	s := &Store{
		orders: make(map[string]*domain.WorkOrder),
		cabins: make(map[string]*domain.BatteryCabin),
		path:   path,
	}
	if path != "" {
		s.load()
	}
	return s
}

func (s *Store) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return
	}
	for _, w := range snap.Orders {
		s.orders[w.ID] = cloneOrder(w)
	}
	for _, c := range snap.Cabins {
		s.cabins[c.ID] = cloneCabin(c)
	}
	s.reservations = snap.Reservations
}

func (s *Store) persist() {
	if s.path == "" {
		return
	}
	snap := snapshot{
		Orders:       s.orderSliceLocked(),
		Cabins:       s.cabinSliceLocked(),
		Reservations: append([]domain.WindowReservation(nil), s.reservations...),
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}

// --- Work orders ---

func (s *Store) SaveOrder(w *domain.WorkOrder) error {
	if w == nil {
		return ErrNilEntity
	}
	s.mu.Lock()
	s.orders[w.ID] = cloneOrder(w)
	s.mu.Unlock()
	s.persist()
	return nil
}

func (s *Store) GetOrder(id string) (*domain.WorkOrder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.orders[id]
	if !ok {
		return nil, false
	}
	return cloneOrder(w), true
}

func (s *Store) ListOrders() []*domain.WorkOrder {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.orderSliceLocked()
}

func (s *Store) DeleteOrder(id string) {
	s.mu.Lock()
	delete(s.orders, id)
	s.mu.Unlock()
	s.persist()
}

// --- Cabins ---

func (s *Store) SaveCabin(c *domain.BatteryCabin) error {
	if c == nil {
		return ErrNilEntity
	}
	s.mu.Lock()
	s.cabins[c.ID] = cloneCabin(c)
	s.mu.Unlock()
	s.persist()
	return nil
}

func (s *Store) GetCabin(id string) (*domain.BatteryCabin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cabins[id]
	if !ok {
		return nil, false
	}
	return cloneCabin(c), true
}

func (s *Store) ListCabins() []*domain.BatteryCabin {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cabinSliceLocked()
}

// --- Reservations ---

func (s *Store) AddReservation(r domain.WindowReservation) {
	s.mu.Lock()
	s.reservations = append(s.reservations, r)
	s.mu.Unlock()
	s.persist()
}

func (s *Store) RemoveReservation(orderID string) {
	s.mu.Lock()
	next := make([]domain.WindowReservation, 0, len(s.reservations))
	for _, r := range s.reservations {
		if r.OrderID != orderID {
			next = append(next, r)
		}
	}
	s.reservations = next
	s.mu.Unlock()
	s.persist()
}

func (s *Store) ListReservations() []domain.WindowReservation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.WindowReservation, len(s.reservations))
	copy(out, s.reservations)
	return out
}

func (s *Store) orderSliceLocked() []*domain.WorkOrder {
	out := make([]*domain.WorkOrder, 0, len(s.orders))
	for _, w := range s.orders {
		out = append(out, cloneOrder(w))
	}
	return out
}

func (s *Store) cabinSliceLocked() []*domain.BatteryCabin {
	out := make([]*domain.BatteryCabin, 0, len(s.cabins))
	for _, c := range s.cabins {
		out = append(out, cloneCabin(c))
	}
	return out
}

func cloneOrder(w *domain.WorkOrder) *domain.WorkOrder {
	if w == nil {
		return nil
	}
	c := *w
	if w.Photos != nil {
		c.Photos = append([]string(nil), w.Photos...)
	}
	if w.Measurements != nil {
		c.Measurements = make(map[string]float64, len(w.Measurements))
		for k, v := range w.Measurements {
			c.Measurements[k] = v
		}
	}
	if w.Events != nil {
		c.Events = append([]domain.Event(nil), w.Events...)
	}
	return &c
}

func cloneCabin(c *domain.BatteryCabin) *domain.BatteryCabin {
	if c == nil {
		return nil
	}
	c2 := *c
	return &c2
}
