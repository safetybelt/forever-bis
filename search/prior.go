package search

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// priorInput identifies the exact canonical gear for a build at a frozen publication.
type priorInput struct {
	AuditRun          string                        `json:"audit_run,omitempty"`
	Findings          []auditEntry                  `json:"findings,omitempty"`
	AuditDigest       string                        `json:"audit_digest,omitempty"`
	ListDigest        string                        `json:"list_digest,omitempty"`
	ProvisionalDigest string                        `json:"provisional_digest,omitempty"`
	Run               string                        `json:"run"`
	Gear              []Item                        `json:"gear"`
	Alternatives      map[string][]priorAlternative `json:"alternatives,omitempty"`
}

type priorAlternative struct {
	Item    Item   `json:"item"`
	Partner *Item  `json:"partner"`
	Origin  string `json:"origin"`
}

// PriorComparison records the build decision. The stage journal records persistent cache hits and elapsed work.
type PriorComparison struct {
	Run            string `json:"run,omitempty"`
	Skipped        string `json:"skipped,omitempty"`
	Compared       bool   `json:"compared"`
	MeasurementHit bool   `json:"measurement_hit"`
	Promoted       bool   `json:"promoted"`
}

func (e *engine) resolvePrior(input *priorInput) (*loadout, error) {
	if input == nil {
		return nil, nil
	}
	e.priorStats = &PriorComparison{Run: input.Run}
	if len(input.Gear) == 0 {
		e.priorStats.Skipped = "no published build"
		return nil, nil
	}
	gear, err := loadoutFromSet(Set{Gear: input.Gear})
	if err != nil {
		return nil, err
	}
	if reason := e.unavailable(gear); reason != "" {
		e.priorStats.Skipped = reason
		return nil, nil
	}
	return &gear, nil
}

func (e *engine) meetsPrior(m Metrics) bool {
	return e.prior == nil || !promotes(*e.prior, m)
}

func (e *engine) refinementStage(stage string) {
	if e.priorStats != nil && e.priorStats.Promoted {
		stage = "promoted prior " + stage
	}
	adapter.SimulationStage(stage)
}

// challengePrior runs after the beam and pinned preset have chosen a finalist.
func (e *engine) challengePrior(prior loadout, finalists []contender) ([]contender, error) {
	adapter.SimulationStage("prior comparison")
	_, e.priorStats.MeasurementHit = e.measured[prior]
	m, err := e.measure(prior)
	if err != nil {
		return nil, err
	}
	e.prior = &m.metrics
	e.priorStats.Compared = true
	if promotes(m.metrics, e.measured[finalists[0].gear].metrics) {
		e.priorStats.Promoted = true
		finalists = append([]contender{{prior, m.metrics.DPS.Mean}}, finalists...)
	}
	return finalists, nil
}

// Read the spec once, before any build search or output write. A screened
// build's own gear is eligible even if another build won the published spec.
func publicationPriors(dir string, s config.Scenario) (map[string]*priorInput, error) {
	if dir == "" || s.Policy == nil && s.OpeningPolicy == nil {
		return nil, nil
	}
	type buildRows struct {
		Best         Set                      `json:"best"`
		Alternatives map[string][]Alternative `json:"alternatives"`
	}
	var published struct {
		buildRows
		Spec   string `json:"spec"`
		Build  string `json:"build"`
		Builds []struct {
			buildRows
			ID string `json:"id"`
		} `json:"talent_comparison"`
	}
	err := readTarget(filepath.Join(dir, "specs", s.Spec), "dps.json", &published)
	missingList := errors.Is(err, os.ErrNotExist)
	if err != nil && !missingList {
		return nil, err
	}
	var run struct {
		ID         string            `json:"run_id"`
		SourceRuns map[string]string `json:"source_runs"`
	}
	if err := readTarget(dir, "run.json", &run); err != nil {
		if missingList && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	latest := run.ID
	if source := run.SourceRuns[s.Spec]; source != "" {
		run.ID = source
	}
	if run.ID == "" || (!missingList && published.Spec != s.Spec) {
		return nil, fmt.Errorf("invalid published baseline for %s", s.Spec)
	}
	sidecar, err := readProvisional(filepath.Join(dir, "runs", run.ID))
	if err != nil {
		return nil, err
	}
	archive, err := readAudit(filepath.Join(dir, "runs", latest), s.Spec)
	if err == nil && archive == nil && latest != run.ID {
		latest = run.ID
		archive, err = readAudit(filepath.Join(dir, "runs", latest), s.Spec)
	}
	if err != nil {
		return nil, err
	}
	sets := map[string]buildRows{}
	for _, row := range published.Builds {
		sets[row.ID] = row.buildRows
	}
	sets[published.Build] = published.buildRows
	priors := make(map[string]*priorInput)
	for _, b := range s.Builds {
		set, ok := sets[b.ID]
		findings := outstanding(archive, b.ID, latest)
		if !ok && len(findings) == 0 {
			continue
		}
		if ok && len(set.Best.Gear) == 0 {
			return nil, fmt.Errorf("missing published gear for %s/%s", s.Spec, b.ID)
		}
		priors[b.ID] = &priorInput{Findings: findings, AuditRun: latest, Run: run.ID, Gear: set.Best.Gear, Alternatives: map[string][]priorAlternative{}}
		for name, rows := range set.Alternatives {
			for _, r := range rows {
				partner := historicalPartner(name, r, set.Best.Gear)
				appendRow := func(it Item) {
					priors[b.ID].Alternatives[name] = append(priors[b.ID].Alternatives[name], priorAlternative{Item: it, Partner: partner, Origin: "ordinary"})
				}
				appendRow(r.Item)
				for _, m := range r.Item.Identical {
					appendRow(Item{ID: m.ID, SuffixID: m.SuffixID, Enchant: r.Item.Enchant})
				}
			}
		}
		for name, rows := range sidecar[s.Spec+"/"+b.ID] {
			priors[b.ID].Alternatives[name] = append(priors[b.ID].Alternatives[name], rows...)
		}

	}
	return priors, nil
}

func historicalPartner(name string, row Alternative, gear []Item) *Item {
	if row.PairedWith != nil || row.EmptyPartner || row.ReplacesOffHand || row.Item.HandType == "HandTypeTwoHand" {
		return row.PairedWith
	}
	slot := adapter.MainHand
	if name == adapter.MainHand.String() {
		slot = adapter.OffHand
	} else if name != adapter.OffHand.String() {
		return nil
	}
	if i := slices.IndexFunc(gear, func(it Item) bool { return it.Slot == slot.String() }); i >= 0 {
		return &gear[i]
	}
	return nil
}

func readProvisional(dir string) (map[string]map[string][]priorAlternative, error) {
	var data map[string]map[string][]struct {
		Item  Item `json:"item"`
		Setup []struct {
			ID      int32 `json:"id"`
			Suffix  int32 `json:"random_suffix"`
			Enchant int32 `json:"enchant"`
		} `json:"setup"`
	}
	err := readTarget(dir, "provisional-options.json", &data)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]map[string][]priorAlternative{}
	for build, slots := range data {
		out[build] = map[string][]priorAlternative{}
		for name, rows := range slots {
			for _, opt := range rows {
				row := priorAlternative{Item: opt.Item, Origin: "provisional"}
				if name == adapter.MainHand.String() || name == adapter.OffHand.String() {
					other := adapter.MainHand
					if name == adapter.MainHand.String() {
						other = adapter.OffHand
					}
					if len(opt.Setup) <= int(other) {
						return nil, fmt.Errorf("missing provisional hand setup for %s/%s", build, name)
					}
					p := opt.Setup[other]
					if p.ID != 0 {
						row.Partner = &Item{ID: p.ID, SuffixID: p.Suffix, Enchant: p.Enchant}
					}
				}
				out[build][name] = append(out[build][name], row)
			}
		}
	}
	return out, nil
}
