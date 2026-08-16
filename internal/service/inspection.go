package service

import (
	"sync"
	"time"

	"energyops/internal/domain"
	"energyops/internal/store"
)

// InspectionService generates round-robin inspection tasks by region on a fixed
// rotation and respects the single-occupancy-per-cabin-slot rule.
type InspectionService struct {
	dispatch   *DispatchService
	store      *store.Store
	regions    []domain.Region
	inspectors map[domain.Region][]string
	slotDur    time.Duration
	mu         sync.Mutex
	rotation   int
}

// NewInspectionService builds an inspection service. slotDur defaults to four
// hours, matching the "每四小时自动轮转派发" requirement.
func NewInspectionService(dispatch *DispatchService, st *store.Store, regions []domain.Region, inspectors map[domain.Region][]string, slotDur time.Duration) *InspectionService {
	if slotDur <= 0 {
		slotDur = 4 * time.Hour
	}
	if len(regions) == 0 {
		regions = []domain.Region{"zone-a"}
	}
	if inspectors == nil {
		inspectors = map[domain.Region][]string{}
	}
	return &InspectionService{
		dispatch:   dispatch,
		store:      st,
		regions:    regions,
		inspectors: inspectors,
		slotDur:    slotDur,
	}
}

// RotationIndex returns the number of rotations performed so far (for tests).
func (s *InspectionService) RotationIndex() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rotation
}

// Rotate advances to the next region and dispatches inspection tasks for it.
func (s *InspectionService) Rotate() ([]*domain.WorkOrder, error) {
	s.mu.Lock()
	region := s.regions[s.rotation%len(s.regions)]
	s.rotation++
	inspectors := s.inspectors[region]
	s.mu.Unlock()
	return s.dispatchForRegion(region, inspectors)
}

// dispatchForRegion creates one inspection order per cabin in the region,
// auto-dispatches an inspector and acquires the rotation window slot.
func (s *InspectionService) dispatchForRegion(region domain.Region, inspectors []string) ([]*domain.WorkOrder, error) {
	now := s.dispatch.now()
	start := now.Truncate(time.Hour)
	if !start.After(now) {
		start = start.Add(time.Hour)
	}
	end := start.Add(s.slotDur)

	var created []*domain.WorkOrder
	idx := 0
	for _, c := range s.store.ListCabins() {
		if c.Region != region {
			continue
		}
		inspector := ""
		if len(inspectors) > 0 {
			inspector = inspectors[idx%len(inspectors)]
			idx++
		}
		w, err := s.dispatch.CreateOrder(CreateOrderRequest{
			CabinID:    c.ID,
			Type:       domain.WorkOrderInspection,
			FaultLevel: domain.FaultLevelNormal,
			CreatedBy:  "scheduler",
			Region:     region,
		})
		if err != nil {
			return created, err
		}
		if _, err := s.dispatch.Dispatch(w.ID, inspector, "scheduler"); err != nil {
			return created, err
		}
		if _, err := s.dispatch.OccupyWindow(w.ID, start, end, "scheduler"); err != nil {
			return created, err
		}
		created = append(created, w)
	}
	return created, nil
}

// DispatchRegion manually triggers inspection generation for a given region,
// used by the HTTP API and tests.
func (s *InspectionService) DispatchRegion(region domain.Region) ([]*domain.WorkOrder, error) {
	s.mu.Lock()
	inspectors := s.inspectors[region]
	s.mu.Unlock()
	return s.dispatchForRegion(region, inspectors)
}
