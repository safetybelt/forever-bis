package search

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/config"
)

func readTarget(dir, file string, value any) error {
	path := filepath.Join(dir, file)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

var errAwaitingWinners = errors.New("waiting for canonical winners")

type targetFiles struct {
	root string
	seen map[string]bool
}

// Verify the dependency graph, including speculative race work which may not
// appear in the published list.
func (f targetFiles) require(id string) error {
	if !filepath.IsLocal(id) || filepath.Base(id) != id {
		return fmt.Errorf("invalid target ID %q", id)
	}
	if f.seen[id] {
		return nil
	}
	var manifest struct {
		ID       string
		Kind     string
		Required []string
	}
	dir := filepath.Join(f.root, id)
	if err := readTarget(dir, "winner.json", &manifest); err != nil {
		// An unfinished target has no winner artifact. Once downloaded, its
		// manifest and result files must all be present and readable.
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
				return fmt.Errorf("%w: %w", errAwaitingWinners, err)
			}
		}
		return err
	}
	if manifest.ID != id {
		return fmt.Errorf("%s: unexpected target %q", id, manifest.ID)
	}
	var files []string
	switch manifest.Kind {
	case "screen":
		files = []string{"screen.json"}
	case "bonus":
		files = []string{"bonus.json"}
	case "race", "build":
		files = []string{"snapshot.json", "checks.json", "result.json"}
	default:
		return fmt.Errorf("%s: unknown target kind %q", id, manifest.Kind)
	}
	for _, file := range files {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			return err
		}
	}
	f.seen[id] = true
	for _, child := range manifest.Required {
		if err := f.require(child); err != nil {
			return err
		}
	}
	return nil
}

func (f targetFiles) build(id string) (BuildSearch, targetSnapshot, error) {
	var result BuildSearch
	var snap targetSnapshot
	if err := f.require(id); err != nil {
		return result, snap, err
	}
	dir := filepath.Join(f.root, id)
	if err := readTarget(dir, "result.json", &result); err != nil {
		return result, snap, err
	}
	if err := readTarget(dir, "snapshot.json", &snap); err != nil {
		return result, snap, err
	}
	result.Best.Metrics.scenario = snap.Spec + "/" + snap.Build
	result.Best.Metrics.iterations = snap.Iterations
	for _, bonus := range result.Best.Bonuses {
		hash := sha256.Sum256([]byte(bonus))
		child := fmt.Sprintf("%s-without-%x", id, hash[:8])
		if err := f.require(child); err != nil {
			return result, snap, err
		}
		var row WithoutBonus
		if err := readTarget(filepath.Join(f.root, child), "bonus.json", &row); err != nil {
			return result, snap, err
		}
		if row.Bonus != bonus {
			return result, snap, fmt.Errorf("%s: expected bonus %q", child, bonus)
		}
		result.Without = append(result.Without, row)
	}
	return result, snap, nil
}

// Compose reads finished winner artifacts unpacked into directories named by
// target ID. Screen order breaks exact DPS ties, as in searchTalentBuilds.
func Compose(s config.Scenario, dir string) (*Result, error) {
	result, err := composeCanonical(s, dir)
	if err != nil {
		return nil, err
	}
	for _, duration := range s.FixedTierSeconds {
		var tier FixedTier
		id := fmt.Sprintf("%s-fixed-%d", s.Spec, duration)
		if err := readTarget(filepath.Join(dir, id), "tier.json", &tier); err != nil {
			return nil, err
		}
		expected := *result.Fight
		expected.Duration = duration
		if tier.FightView != expected || len(tier.Rows) != len(s.Builds) {
			return nil, fmt.Errorf("%s: incomplete or mismatched tier", id)
		}
		result.FixedTiers = append(result.FixedTiers, tier)
	}
	return result, nil
}

func composeCanonical(s config.Scenario, dir string) (*Result, error) {
	f := targetFiles{dir, map[string]bool{}}
	id := s.Spec + "-screen"
	var order []string
	if _, err := os.Stat(filepath.Join(dir, id)); errors.Is(err, os.ErrNotExist) {
		for _, b := range s.Builds {
			order = append(order, b.ID)
		}
	} else {
		if err := f.require(id); err != nil {
			return nil, err
		}
		var screen struct{ Full, Local []string }
		if err := readTarget(filepath.Join(dir, id), "screen.json", &screen); err != nil {
			return nil, err
		}
		order = append(screen.Full, screen.Local...)
		if len(order) != len(s.Builds) || len(screen.Full) == 0 {
			return nil, fmt.Errorf("%s: incomplete build screen", id)
		}
	}
	reports := make(map[string]BuildSearch)
	races := make(map[string][]RaceResult)
	var winner targetSnapshot
	for _, build := range order {
		idx := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == build })
		if _, duplicate := reports[build]; duplicate || idx < 0 {
			return nil, fmt.Errorf("%s: unexpected build %q", id, build)
		}
		report, snap, err := f.build(s.Spec + "-" + build + "-build")
		if err != nil {
			return nil, err
		}
		if fight := canonicalFight(s); fight != nil && (snap.Fight == nil || *snap.Fight != *fight) {
			return nil, fmt.Errorf("%s/%s: canonical checkpoint fight mismatch", s.Spec, build)
		}
		if snap.Spec != s.Spec || snap.Build != build || report.Build != build || snap.Race != s.DefaultRace {
			return nil, fmt.Errorf("%s/%s: mismatched build output", s.Spec, build)
		}
		for _, race := range s.EligibleRaces {
			if !slices.ContainsFunc(snap.Races, func(row RaceResult) bool { return row.Race == race.String() }) {
				return nil, fmt.Errorf("%s/%s: race comparison missing eligible race %s", s.Spec, build, race)
			}
		}
		if len(snap.Races) == 0 || len(snap.Races) != len(s.EligibleRaces) {
			return nil, fmt.Errorf("%s/%s: unexpected race comparison size %d", s.Spec, build, len(snap.Races))
		}
		report.WeaponPartners = report.WeaponPartners.verified(s, s.Builds[idx], report.Best, "dps")
		report.StatWeights = snap.StatWeights
		races[build] = snap.Races
		reports[build] = report
		if winner.Build == "" || report.Best.Metrics.DPS.Mean > reports[winner.Build].Best.Metrics.DPS.Mean {
			winner = snap
		}
	}
	result := &Result{Fight: canonicalFight(s), PageNotes: append([]config.PageNote{}, s.PageNotes...), Spec: s.Spec, BuildSearch: reports[winner.Build], Races: winner.Races}
	for _, b := range s.Builds {
		report := reports[b.ID]
		result.addBuild(b, report)
		if b.ID == winner.Build {
			continue
		}
		for i := range races[b.ID] {
			row := &races[b.ID][i]
			change := difference(row.Gear.Metrics, result.Best.Metrics)
			row.ChangeFromBiS = &change
		}
		result.Builds[len(result.Builds)-1].BuildComparison = &BuildComparison{
			AlternativesPolicy: report.AlternativesPolicy, WeaponPartners: report.WeaponPartners, Alternatives: report.Alternatives, LongCooldownAlternatives: report.LongCooldownAlternatives, AlternativeSlots: report.AlternativeSlots,
			Restricted: report.Restricted, Ties: report.Ties, Races: races[b.ID],
		}
	}
	if winner.ChallengerRace != 0 {
		child := fmt.Sprintf("%s-%s-race-%d", s.Spec, winner.Build, winner.ChallengerRace)
		report, snap, err := f.build(child)
		if err != nil {
			return nil, err
		}
		if snap.Build != winner.Build || snap.Spec != s.Spec || snap.Race != winner.ChallengerRace {
			return nil, fmt.Errorf("%s: mismatched race output", child)
		}
		result.OtherRace = report.challenger()
	}
	return result, nil
}
