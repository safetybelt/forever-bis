// Package results assembles simulator artifacts into the public results tree.
package results

import (
	"time"

	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/search"
	"github.com/safetybelt/forever-bis/tierlist"
)

const schemaVersion = 8
const tankListVersion = 9

type List string

const (
	DPS          List = "dps"
	TankThreat   List = "tank-threat"
	TankSurvival List = "tank-survival"
)

func listsFor(role config.Role) []List {
	if role == config.Tank {
		return []List{TankThreat, TankSurvival}
	}
	return []List{DPS}
}

type Status string

const (
	Complete   Status = "complete"
	Incomplete Status = "incomplete"
	Pending    Status = "pending"
)

type Work struct {
	WallSeconds   float64 `json:"wall_seconds"`
	RunnerSeconds float64 `json:"runner_seconds"`
	SimsRun       int64   `json:"sims_run"`
	Iterations    int64   `json:"iterations"`
	CacheHits     int64   `json:"cache_hits"`
}

type Target struct {
	PriorComparison    *search.PriorComparison         `json:"prior_comparison,omitempty"`
	AlternativesPasses []search.AlternativesPassCounts `json:"alternatives_passes,omitempty"`
	Pruning            []prune.Counts                  `json:"pruning,omitempty"`
	Work
	Stages       map[string]Work `json:"stages"`
	Mode         string          `json:"mode,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	BaseRun      string          `json:"base_run,omitempty"`
	Fingerprints *Fingerprints   `json:"fingerprints,omitempty"`
	WeeklyAudit  *WeeklyAudit    `json:"weekly_audit,omitempty"`
}

type Fingerprints struct {
	Engine       string `json:"engine"`
	Sim          string `json:"sim"`
	Settings     string `json:"settings"`
	Pool         string `json:"pool"`
	Dependencies string `json:"dependencies"`
}

type WeeklyAudit struct {
	Passed bool    `json:"passed"`
	GapPct float64 `json:"gap_pct"`
}

// Metadata is provided by the caller so assembly never reads the clock or Git.
type Metadata struct {
	DurationRunnerSeconds map[int]float64   `json:"duration_runner_seconds,omitempty"`
	Continuations         int               `json:"continuations"`
	RunID                 string            `json:"run_id"`
	Timestamp             time.Time         `json:"timestamp"`
	UpstreamCommit        string            `json:"upstream_commit"`
	Commit                string            `json:"commit"`
	Status                Status            `json:"status"`
	WallSeconds           float64           `json:"wall_seconds"`
	RunnerSeconds         float64           `json:"runner_seconds"`
	Targets               map[string]Target `json:"targets"`
	SourceRuns            map[string]string `json:"source_runs,omitempty"`
	ChangeReason          ChangeReason      `json:"change_reason,omitempty"`
}

type Spec struct {
	Role   config.Role     `json:"role"`
	Status Status          `json:"status"`
	Lists  map[List]Status `json:"lists"`
}

type Run struct {
	SchemaVersion int `json:"schema_version"`
	Metadata
	config.RunMetadata
	Specs map[string]Spec `json:"specs"`
}

type TierList struct {
	Fixed         []tierlist.Ranking `json:"fixed_dps,omitempty"`
	SchemaVersion int                `json:"schema_version"`
	DPS           tierlist.Ranking   `json:"dps"`
	Tank          tierlist.Ranking   `json:"tank"`
}
