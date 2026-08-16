package domain

import "time"

// BatteryCabin models a 储能电池舱 physical entity, one of the three physical
// assets alongside the wind/solar station and the black-start control panel.
type BatteryCabin struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Region       Region      `json:"region"`
	Status       CabinStatus `json:"status"`
	Temperature  float64     `json:"temperature"`
	TempAlarm    bool        `json:"temp_alarm"`
	OffGridSince time.Time   `json:"off_grid_since"`
}

// InOffGridSupply reports whether the cabin is currently in 离网保供 state, the
// condition that forces work orders to auto-suspend at start time.
func (c *BatteryCabin) InOffGridSupply() bool {
	return c != nil && c.Status == CabinOffGridSupply
}

// OffGridDuration returns how long the cabin has been supplying off-grid power.
// The team leader uses this together with the generation forecast to choose a
// low-valley maintenance window that does not compete with supply-critical periods.
func (c *BatteryCabin) OffGridDuration(now time.Time) time.Duration {
	if c == nil || c.OffGridSince.IsZero() {
		return 0
	}
	return now.Sub(c.OffGridSince)
}
