// Package main is the entry point for the energy-storage operations service.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"energyops/internal/config"
	"energyops/internal/domain"
	"energyops/internal/httpapi"
	"energyops/internal/scheduler"
	"energyops/internal/service"
	"energyops/internal/store"
)

func main() {
	cfgPath := os.Getenv("ENERGYOPS_CONFIG")
	if cfgPath == "" {
		cfgPath = "config.json"
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("config load: %v (using defaults)", err)
	}

	rotation, _ := time.ParseDuration(cfg.RotationInterval)
	promote, _ := time.ParseDuration(cfg.PromoteInterval)
	maint, _ := time.ParseDuration(cfg.MaintenanceDuration)

	st := store.New(cfg.DataPath)
	seed(st)

	forecast := service.DefaultForecast()
	notifier := service.NewLoggingNotifier(log.Default())
	dispatch := service.New(st, forecast, notifier,
		service.WithLowValleyThreshold(cfg.LowValleyThreshold),
		service.WithMaintenanceDuration(maint),
	)
	inspect := service.NewInspectionService(dispatch, st, defaultRegions(), defaultInspectors(), 4*time.Hour)
	sched := scheduler.New(inspect, dispatch, st, rotation, promote, log.Default())

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	sched.Start(ctx)

	srv := httpapi.NewServer(dispatch, inspect, st)
	httpServer := &http.Server{
		Addr:    cfg.HTTPAddr,
		Handler: srv.Handler(),
	}
	go func() {
		<-ctx.Done()
		shutdown, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShutdown()
		_ = httpServer.Shutdown(shutdown)
	}()

	log.Printf("energy-ops listening on %s", cfg.HTTPAddr)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("http server: %v", err)
	}
}

func defaultRegions() []domain.Region {
	return []domain.Region{"zone-a", "zone-b", "zone-c"}
}

func defaultInspectors() map[domain.Region][]string {
	return map[domain.Region][]string{
		"zone-a": {"insp-a1", "insp-a2"},
		"zone-b": {"insp-b1", "insp-b2"},
		"zone-c": {"insp-c1", "insp-c2"},
	}
}

// seed creates a small set of cabins on first start so the API is usable
// immediately without external configuration.
func seed(st *store.Store) {
	if len(st.ListCabins()) > 0 {
		return
	}
	cabins := []*domain.BatteryCabin{
		{ID: "cabin-a", Name: "1号储能电池舱", Region: "zone-a", Status: domain.CabinOnline},
		{ID: "cabin-b", Name: "2号储能电池舱", Region: "zone-b", Status: domain.CabinOnline},
		{ID: "cabin-c", Name: "3号储能电池舱", Region: "zone-c", Status: domain.CabinOnline},
	}
	for _, c := range cabins {
		_ = st.SaveCabin(c)
	}
}
