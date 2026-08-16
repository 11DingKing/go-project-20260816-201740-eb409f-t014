// Package scheduler runs the four-hour inspection rotation and a periodic sweep
// that promotes queued work orders whose cabin slots have been released, e.g.
// after a process restart left an order queued without an inline promotion.
package scheduler

import (
	"context"
	"log"
	"time"

	"energyops/internal/service"
	"energyops/internal/store"
)

// Scheduler drives background rotation and queue promotion.
type Scheduler struct {
	inspect  *service.InspectionService
	dispatch *service.DispatchService
	store    *store.Store
	rotation time.Duration
	promote  time.Duration
	log      *log.Logger
	done     chan struct{}
}

// New creates a scheduler. Zero durations fall back to four hours and one minute.
func New(inspect *service.InspectionService, dispatch *service.DispatchService, st *store.Store, rotation, promote time.Duration, logger *log.Logger) *Scheduler {
	if rotation <= 0 {
		rotation = 4 * time.Hour
	}
	if promote <= 0 {
		promote = time.Minute
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Scheduler{
		inspect:  inspect,
		dispatch: dispatch,
		store:    st,
		rotation: rotation,
		promote:  promote,
		log:      logger,
		done:     make(chan struct{}),
	}
}

// Start launches the background loop until ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	go s.run(ctx)
}

// Wait blocks until the background loop has stopped.
func (s *Scheduler) Wait() {
	<-s.done
}

func (s *Scheduler) run(ctx context.Context) {
	defer close(s.done)
	rot := time.NewTicker(s.rotation)
	defer rot.Stop()
	prom := time.NewTicker(s.promote)
	defer prom.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rot.C:
			if _, err := s.inspect.Rotate(); err != nil {
				s.log.Printf("inspection rotation: %v", err)
			}
		case <-prom.C:
			s.PromoteOnce()
		}
	}
}

// PromoteOnce promotes queued orders for every cabin, a recovery sweep.
func (s *Scheduler) PromoteOnce() {
	for _, c := range s.store.ListCabins() {
		s.dispatch.PromoteQueued(c.ID)
	}
}
