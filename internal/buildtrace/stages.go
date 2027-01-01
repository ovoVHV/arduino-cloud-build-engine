// Package buildtrace describes private operational timings, not public build output.
package buildtrace

// Stages contains only counters, durations and bounded status labels. Library
// positions correspond to the existing ordered SDK name list in the build fact.
type Stages struct {
	CLI        bool      `json:"cli,omitempty"`
	PriorMS    int64     `json:"prior_ms"`
	ProfileMS  int64     `json:"profile_ms"`
	ResolveMS  int64     `json:"resolve_ms"`
	SetupMS    int64     `json:"setup_ms"`
	SketchMS   *int64    `json:"sketch_ms,omitempty"`
	WaitMS     int64     `json:"wait_ms"`
	OverrideMS *int64    `json:"override_ms,omitempty"`
	LinkMS     *int64    `json:"link_ms,omitempty"`
	PackMS     int64     `json:"pack_ms"`
	CLIMS      int64     `json:"cli_ms,omitempty"`
	UnitHits   int       `json:"unit_hits"`
	Units      int       `json:"units"`
	Libraries  []Library `json:"libs,omitempty"`
}

type Library struct {
	Status  string `json:"status"`
	WorkMS  int64  `json:"work_ms,omitempty"`
	PlanHit bool   `json:"plan_hit,omitempty"`
}
