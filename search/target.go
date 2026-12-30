package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

const (
	TankSurvivalTarget = "tank-survival"
	TankThreatTarget   = "tank-threat"
)

type ThreatFloor struct {
	TPSRule config.AggroRule `json:"tps_rule"`
	TPSMin  float64          `json:"tps_min"`
}

// Target describes a build, race, set bonus, or screen job.
type Target struct {
	progress             *survivalProgress
	disableWeaponCapture bool
	simulator            SurvivalSimulator
	// SurvivalRun is the composition output containing specs/<spec>/tank-threat-input.json.
	SurvivalRun   string       `json:",omitempty"`
	DPSRun        string       `json:",omitempty"`
	SurvivalFloor *ThreatFloor `json:"-"`
	Duration      int
	Kind          string
	Spec          string
	Build         string
	Bonus         string
	Checkpoint    string
	ReferenceRace adapter.Race
}

// A later job needs the exact retained suffixes and weights of the last
// pruning round. Re-pruning at the winner could select a different pool.
type targetSnapshot struct {
	AuditRun           string                              `json:"audit_run,omitempty"`
	AuditSamples       map[string]auditSample              `json:"audit_samples,omitempty"`
	Prior              *PriorComparison                    `json:"prior_comparison,omitempty"`
	BestPair           *adapter.EquipmentSpec              `json:"best_pair,omitempty"`
	AlternativesPasses []AlternativesPassCounts            `json:"alternatives_passes,omitempty"`
	StatWeights        StatWeights                         `json:"stat_weights,omitempty"`
	Fight              *FightView                          `json:"fight,omitempty"`
	EffectWeights      *adapter.GearWeights                `json:"effect_screen_weights,omitempty"`
	Pruning            []prune.Counts                      `json:"pruning,omitempty"`
	EffectGear         *adapter.EquipmentSpec              `json:"effect_screen_gear,omitempty"`
	EffectFloors       map[adapter.ItemSlot][]prune.Floor  `json:"effect_screen_floors,omitempty"`
	EffectPass         map[adapter.ItemSlot]map[int32]bool `json:"effect_pass,omitempty"`
	SearchFingerprint  string                              `json:"search_fingerprint,omitempty"`
	Screened           bool                                `json:"screened"`
	Races              []RaceResult                        `json:"races,omitempty"`
	Iterations         []float64                           `json:"dps_iterations"`
	Breaking           map[string]*adapter.EquipmentSpec   `json:"breaking_swaps"`
	Spec               string                              `json:"spec"`
	Build              string                              `json:"build"`
	Race               adapter.Race                        `json:"race"`
	Metrics            Metrics                             `json:"metrics"`
	Bonuses            []string                            `json:"bonuses"`
	Gear               *adapter.EquipmentSpec              `json:"gear"`
	Weights            adapter.GearWeights                 `json:"weights"`
	Candidates         map[adapter.ItemSlot][]pool.ItemKey `json:"candidates"`
	ChallengerRace     adapter.Race                        `json:"challenger_race,omitempty"`
	ChallengerGear     *adapter.EquipmentSpec              `json:"challenger_gear,omitempty"`
}

func snapshotBuild(s config.Scenario, r *buildRun) targetSnapshot {
	out := targetSnapshot{Prior: r.priorStats, AlternativesPasses: r.passCounts, StatWeights: r.report.StatWeights, Fight: canonicalFight(s), Spec: s.Spec, Build: r.report.Build, Race: r.base.Player.Race, Metrics: r.report.Best.Metrics, Bonuses: r.report.Best.Bonuses,
		Gear: r.best.equipment(), Weights: r.weights, Candidates: map[adapter.ItemSlot][]pool.ItemKey{}}
	if r.bestPair[adapter.OffHand].ID != 0 {
		out.BestPair = r.bestPair.equipment()
	}
	for _, round := range r.pruning {
		out.Pruning = append(out.Pruning, round.Counts)
		if round.Gear != nil {
			out.EffectWeights = &r.pruningWeights
		}
		out.EffectGear = round.Gear
		out.EffectFloors = round.Floors
	}
	out.EffectPass = r.selected.EffectPass
	out.Iterations = out.Metrics.iterations
	out.Breaking = make(map[string]*adapter.EquipmentSpec, len(r.breaking))
	for name, row := range r.breaking {
		out.Breaking[name] = row.gear.equipment()
	}
	for slot, items := range r.selected.BySlot {
		for _, item := range items {
			out.Candidates[slot] = append(out.Candidates[slot], item.Key())
		}
	}
	return out
}

func (snap targetSnapshot) simulateWithoutBonus(s config.Scenario, b config.TalentBuild, all *catalog, rc config.Ranking, bonus string, sims simulations) (WithoutBonus, error) {
	if !slices.Contains(snap.Bonuses, bonus) {
		return WithoutBonus{}, fmt.Errorf("bonus %q is absent on %s/%s", bonus, s.Spec, b.ID)
	}
	base := pb.CloneOf(b.Settings)
	base.Player.Race = snap.Race
	choices := all.Pool
	choices.EffectPass = snap.EffectPass
	choices.BySlot = make(map[adapter.ItemSlot][]*pool.Item)
	for slot, keys := range snap.Candidates {
		if slot < 0 || slot > adapter.Ranged {
			return WithoutBonus{}, fmt.Errorf("invalid saved slot %d", slot)
		}
		for _, key := range keys {
			item := all.items[slot][key]
			if item == nil {
				return WithoutBonus{}, fmt.Errorf("saved candidate %+v missing from %s", key, slot)
			}
			choices.BySlot[slot] = append(choices.BySlot[slot], item)
		}
	}
	e := engine{upstreamPin: s.FightProfileProvenance.UpstreamCommit, directory: s.UpstreamDirectory, selection: s.Alternatives, policy: s.Policy, id: s.Spec + "/" + b.ID, base: base, all: all, cfg: rc, weights: snap.Weights, selected: choices, sims: sims, measured: map[loadout]measurement{}}
	winner := fromProto(snap.Gear)
	var breaking contender
	if gear := snap.Breaking[bonus]; gear != nil {
		g := fromProto(gear)
		m, err := e.measure(g)
		if err != nil {
			return WithoutBonus{}, err
		}
		breaking = contender{g, m.metrics.DPS.Mean}
	}
	baseline := snap.Metrics
	baseline.scenario, baseline.iterations = e.id, snap.Iterations
	if len(snap.Iterations) == 0 || snap.Breaking == nil {
		// Older snapshots lack paired iterations and the measured breaking swap.
		m, err := e.measure(winner)
		if err != nil {
			return WithoutBonus{}, err
		}
		baseline = m.metrics
		swaps, err := e.alternatives(winner, nil)
		if err != nil {
			return WithoutBonus{}, err
		}
		breaking = e.bestBreakingSwaps(winner, swaps)[bonus]
	}
	return e.withoutBonus(bonus, winner, baseline, breaking)
}

type gapWriter func(string, Target, *engine, *config.Catalog, *config.SearchPolicy, loadout, bool) error

// RunTarget runs a fast target and records quality checks alongside its output.
func RunTarget(c *config.Catalog, upstream adapter.Presets, task Target, dir string, asOf time.Time) error {
	return runTarget(c, upstream, task, dir, asOf, false, nil)
}

func runTarget(catalog *config.Catalog, upstream adapter.Presets, task Target, dir string, asOf time.Time, exhaustive bool, gap gapWriter) error {
	cfg := *catalog
	c := &cfg
	role := config.DPS
	if task.Kind == TankSurvivalTarget || task.Kind == TankThreatTarget {
		role = config.Tank
	}
	si := slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Role == role && s.Spec == task.Spec })
	if si < 0 || dir == "" {
		return fmt.Errorf("missing scenario or checkpoint directory for %+v", task)
	}
	s := c.Scenarios[si]
	policy := s.Policy
	if exhaustive {
		c.Ranking.TargetErrorPct = policy.Exhaustive.TargetErrorPct
		s.OpeningPolicy = policy
		s.Policy = nil
	}
	bi := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == task.Build })
	if bi < 0 {
		return fmt.Errorf("%s: unknown build %s", s.Spec, task.Build)
	}
	b := s.Builds[bi]
	one := *c
	one.Scenarios = []config.Scenario{s}
	pools, err := pool.Build(&one, upstream, asOf)
	if err != nil {
		return err
	}
	all := indexPool(pools[s.Spec])
	return withSegment(c, upstream, s, b, dir, task, func(task Target) error {
		return executeTarget(c, s, b, task, dir, &all, liveSimulations{}, policy, gap)
	})
}

func executeTarget(c *config.Catalog, s config.Scenario, b config.TalentBuild, task Target, dir string, all *catalog, sims buildSimulations, policy *config.SearchPolicy, gap gapWriter) error {
	var err error
	if task.Kind == TankSurvivalTarget || task.Kind == TankThreatTarget {
		return tankTarget(c, s, b, task, dir, all, sims)
	}
	var run *buildRun
	if task.Kind == "audit" {
		return runSearchAudit(s, all, c.Ranking, dir, sims)
	}
	if task.Kind == "fixed" {
		adapter.SimulationStage(fmt.Sprintf("fixed %d seconds", task.Duration))
		result, err := composeCanonical(s, filepath.Join(dir, "input"))
		if errors.Is(err, errAwaitingWinners) {
			return os.WriteFile(filepath.Join(dir, "incomplete"), []byte(errAwaitingWinners.Error()), 0644)
		}
		if err != nil {
			return err
		}
		tier, err := measureFixed(s, result, task.Duration, all, c.Ranking, sims.loadout)
		if err != nil {
			return err
		}
		return saveTarget(dir, "tier.json", tier)
	}
	fingerprint, err := policy.Fingerprint(s.Alternatives, c.Pruning, c.Ranking, adapter.EncounterTags(b.Settings.GetEncounter()))
	if err != nil {
		return err
	}
	fingerprint = fmt.Sprintf("singleton-coverage-v1/%s/%s/%g/%g", fingerprint, s.FightProfileVersion, b.Settings.GetEncounter().GetDuration(), b.Settings.GetEncounter().GetDurationVariation())
	if task.Kind == "build" {
		var prior *priorInput
		if s.Policy != nil || s.OpeningPolicy != nil {
			err := readTarget(filepath.Join(dir, "input"), "prior.json", &prior)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		run, err = searchBuildWithPrior(s, b, s.DefaultRace, all, c.Pruning, c.Ranking, sims, fullGearSearch, prior, !task.disableWeaponCapture)
	} else {
		data, err := os.ReadFile(filepath.Join(dir, "input", "snapshot.json"))
		if err != nil {
			return err
		}
		var snap targetSnapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			return err
		}
		if snap.SearchFingerprint != "" && snap.SearchFingerprint != fingerprint {
			return fmt.Errorf("saved target has different search settings; run the full build again")
		}
		if snap.Spec != s.Spec || snap.Build != b.ID || snap.Gear == nil {
			return fmt.Errorf("unexpected input snapshot for %+v", task)
		}
		switch task.Kind {
		case "bonus":
			adapter.SimulationStage("set bonus")
			base := pb.CloneOf(b.Settings)
			base.Player.Race = snap.Race
			limit, err := parseBonus(task.Bonus)
			if err != nil {
				return err
			}
			e := engine{upstreamPin: s.FightProfileProvenance.UpstreamCommit, directory: s.UpstreamDirectory, id: s.Spec + "/" + b.ID, base: base, all: all, cfg: c.Ranking, sims: sims, limit: limit, measured: map[loadout]measurement{}}
			var row WithoutBonus
			if !slices.Contains(snap.Bonuses, task.Bonus) && s.Policy == nil && gap != nil && os.Getenv("GAP_REFERENCE") != "" {
				g := fromProto(snap.Gear)
				if !all.legal(g, limit) {
					return fmt.Errorf("unconstrained winner still activates excluded bonus")
				}
				if _, err = e.measure(g); err != nil {
					return err
				}
				best, err := e.set(g)
				if err != nil {
					return err
				}
				row = WithoutBonus{Bonus: task.Bonus, Best: best, Change: difference(snap.Metrics, snap.Metrics)}
			} else {
				row, err = snap.simulateWithoutBonus(s, b, all, c.Ranking, task.Bonus, sims)
			}
			if err != nil {
				return err
			}
			if err := saveTarget(dir, "bonus.json", row); err != nil {
				return err
			}
			if gap == nil {
				return nil
			}
			g, err := loadoutFromSet(row.Best)
			if err != nil {
				return err
			}
			return gap(dir, task, &e, c, policy, g, false)
		case "race":
			if task.ReferenceRace != 0 && task.ReferenceRace != snap.ChallengerRace {
				snap.ChallengerRace = task.ReferenceRace
				snap.ChallengerGear = snap.Gear
			}
			if snap.ChallengerGear == nil || snap.ChallengerRace == s.DefaultRace {
				return fmt.Errorf("missing winning challenger")
			}
			result, runErr := rerunRace(s, b, snap.ChallengerRace, fromProto(snap.ChallengerGear), all, c.Pruning, c.Ranking, sims)
			if runErr != nil {
				return runErr
			}
			run = result
		default:
			return fmt.Errorf("unknown acceptance task %+v", task)
		}
	}
	if err != nil {
		return err
	}
	if err := run.publishLongCooldown(); err != nil {
		return err
	}
	checks := run.report.checks
	if task.Kind == "build" {
		checks = append(checks, coverageChecks(run)...)
	}
	if run.policyOff != nil {
		if err := saveTarget(dir, "policy-off.json", run.policyOff); err != nil {
			return err
		}
	}
	snap := snapshotBuild(s, run)
	snap.SearchFingerprint = fingerprint
	if task.Kind == "build" && len(run.sampled) > 0 {
		snap.AuditRun = os.Getenv("LOGICAL")
		run.profile = s.FightProfileVersion
		snap.AuditSamples, err = run.samplesForAudit()
		if err != nil {
			return err
		}
	}
	if task.Kind == "build" || gap == nil {
		_, pair, reason := all.presetEligibility(b)
		check := Check{Name: "beat the preset", Subject: b.ID, Passed: true, Skipped: reason}
		if reason == "" {
			adapter.SimulationStage("preset check")
			check, err = presetCheck(s, b, pair, snap.Race, run.report.Best.Metrics, c.Ranking, sims)
			if err != nil {
				return err
			}
		}
		checks = append(checks, check)
	}
	if err := saveTarget(dir, "checks.json", checks); err != nil {
		return err
	}
	if task.Kind == "build" {
		adapter.SimulationStage("race comparison")
		races, race, gear, err := run.compareRaces(s, c.Pruning)
		if err != nil {
			return err
		}
		snap.StatWeights = run.report.StatWeights
		snap.Races = races
		if len(races) != len(s.EligibleRaces) {
			return fmt.Errorf("race comparison incomplete")
		}
		if race != s.DefaultRace {
			snap.ChallengerRace, snap.ChallengerGear = race, gear.equipment()
		}
	}
	snap.Screened = run.report.Screened
	if err := saveTarget(dir, "snapshot.json", snap); err != nil {
		return err
	}
	if err := saveTarget(dir, "result.json", run.report); err != nil {
		return err
	}
	if gap != nil {
		return gap(dir, task, &run.engine, c, policy, run.best, snap.Screened)
	}
	return nil
}

func loadoutFromSet(set Set) (loadout, error) {
	var g loadout
	for _, item := range set.Gear {
		found := false
		for i := range g {
			if adapter.ItemSlot(i).String() != item.Slot {
				continue
			}
			if item.ID <= 0 || g[i].ID != 0 {
				return g, fmt.Errorf("invalid saved item in %s", item.Slot)
			}
			g[i] = piece{pool.ItemKey{ID: item.ID, SuffixID: item.SuffixID}, item.Enchant}
			found = true
			break
		}
		if !found {
			return g, fmt.Errorf("unknown saved slot %q", item.Slot)
		}
	}
	return g, nil
}

func saveTarget(dir, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	output := filepath.Join(dir, "output")
	if err := os.MkdirAll(output, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(output, name), data, 0644)
}
