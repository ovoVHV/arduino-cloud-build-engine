package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/cache"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
)

func localDashboard(ctx context.Context, addr string, monitor *ops.Monitor) {
	if addr == "" {
		return
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("ops address must be a loopback IP:port")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	handler, err := monitor.WithLogin(os.Getenv("ACBE_OPS_AUTH_FILE"))
	if err != nil {
		ln.Close()
		log.Printf("ops listener disabled: %v", err)
		return
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	go func() {
		if e := srv.Serve(ln); e != nil && e != http.ErrServerClosed {
			log.Printf("ops listener: %v", e)
		}
	}()
}
func manage(ctx context.Context, runners []*compiler.Runner, apply bool, budget int, monitor *ops.Monitor, reg *metrics.Registry) {
	compiler.ManageCaches(ctx, runners, cache.Policy{Apply: apply, Budget: int64(budget) << 20}, func(r cache.Report) {
		monitor.Cache(r)
		reg.SetGauge("acbe_runtime_disk_percent", nil, float64(r.UsedPercent))
		for key, n := range r.Sizes {
			reg.SetGauge("acbe_runtime_cache_bytes", map[string]string{"kind": key}, float64(n))
		}
		reg.IncCounter("acbe_runtime_cache_reclaimed_bytes_total", nil, float64(r.Reclaimed))
	})
}
