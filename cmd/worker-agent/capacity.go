package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

type pressureControl struct{ limit, high, low int }

func (c *pressureControl) step(s ops.Capacity) ops.Capacity {
	if c.limit < 1 {
		c.limit = s.Max
	}
	s.Reason = "正常"
	switch {
	case s.FreeMiB <= 0 || s.CPU < 0 || s.Memory < 0:
		c.high, c.low = 0, 0
		s.Reason = "采样不可用，保持当前并发"
	case s.FreeMiB < 384 || s.Memory >= 25:
		c.limit, c.high, c.low = 1, 0, 0
		s.Reason = "内存紧张，暂停新增并发"
	case s.FreeMiB < 768 || s.Memory >= 8 || s.CPU >= 75:
		c.high++
		c.low = 0
		if c.high >= 3 {
			c.limit = max(1, c.limit-1)
			c.high = 0
		}
		s.Reason = "主机压力较高"
	case s.FreeMiB >= 1152 && s.Memory < 2 && s.CPU < 40:
		c.high = 0
		c.low++
		if c.low >= 6 {
			c.limit = min(c.limit+1, s.Max)
			c.low = 0
		}
		if c.limit < s.Max {
			s.Reason = "等待持续空闲，分步恢复"
		}
	default:
		c.high, c.low = 0, 0
		s.Reason = "保持当前并发"
	}
	s.Limit = c.limit
	return s
}

func readPressure(resource string) float64 {
	data, err := os.ReadFile("/proc/pressure/" + resource)
	var avg float64
	if err != nil {
		return -1
	}
	if _, err = fmt.Sscanf(string(data), "some avg10=%f", &avg); err != nil {
		return -1
	}
	return avg
}
func watchCapacity(ctx context.Context, g *worker.PriorityCompileGate, maxSlots int, m *ops.Monitor, reg *metrics.Registry) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var ctl pressureControl
	for {
		data, _ := os.ReadFile("/proc/meminfo")
		var kib int
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemAvailable:") {
				fmt.Sscanf(line, "MemAvailable: %d", &kib)
				break
			}
		}
		s := ctl.step(ops.Capacity{Max: maxSlots, FreeMiB: kib / 1024, CPU: readPressure("cpu"), Memory: readPressure("memory")})
		g.SetLimit(s.Limit)
		m.Capacity(s)
		reg.SetGauge("acbe_compile_slot_limit", nil, float64(s.Limit))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
