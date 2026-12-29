package search

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// The request selects the seeded sample block. Origin and length identify
// which execution and prefix of that request supplied the observations.
type placeSample struct {
	Request string                 `json:"request"`
	Origin  adapter.SampleOrigin   `json:"origin"`
	Samples int                    `json:"samples"`
	Block   string                 `json:"block_sha256"`
	Gear    *adapter.EquipmentSpec `json:"gear"`
}

type supportingPlace struct {
	Row    int            `json:"row_index"`
	Member pool.ItemKey   `json:"member"`
	Fold   []pool.ItemKey `json:"fold"`
	Sample placeSample    `json:"sample"`
	Shared int            `json:"shared_samples"`
	Gain   float64        `json:"gain"`
	Margin float64        `json:"margin"`
	Unit   string         `json:"unit"`
}

type placeProof struct {
	Quota      int               `json:"quota"`
	Challenger placeSample       `json:"challenger"`
	Places     []supportingPlace `json:"places"`
}

func (e *engine) placeSample(g loadout, m Metrics) (placeSample, error) {
	request, err := e.auditRequest(g)
	// Hash the ordered float64 prefix in little-endian form so the record
	// independently identifies the actual observations used for the verdict.
	block := make([]byte, 0, len(m.iterations)*8)
	for _, v := range m.iterations {
		block = binary.LittleEndian.AppendUint64(block, math.Float64bits(v))
	}
	return placeSample{Request: request, Origin: m.sampleOrigin, Samples: len(m.iterations), Block: fmt.Sprintf("%x", sha256.Sum256(block)), Gear: g.equipment()}, err
}

func (e *engine) slotMetrics(g loadout, slot adapter.ItemSlot) (Metrics, error) {
	m, err := e.objectiveMetrics(g)
	if err != nil || !e.currentEvidence || slot != adapter.MainHand && slot != adapter.OffHand {
		return m, err
	}
	if e.cfg.TargetErrorPct > 0 && !(m.DPS.Error95 <= m.DPS.Mean*e.cfg.TargetErrorPct/100) {
		return Metrics{}, fmt.Errorf("weapon sample block exceeds %.4g%% precision target (%d samples)", e.cfg.TargetErrorPct, m.DPS.Samples)
	}
	return m, nil
}

func (p *placeProof) consider(e *engine, slot adapter.ItemSlot, aliases []loadout, member measuredCutoff, candidate Metrics) error {
	if candidate.scenario == "" || candidate.scenario != member.metrics.scenario {
		return nil
	}
	diff := pairedDifference(member.metrics.iterations, candidate.iterations)
	if !(diff.gap > diff.margin) {
		return nil
	}
	fold := make([]pool.ItemKey, 0, len(aliases))
	for _, alias := range aliases {
		key := alias[slot].ItemKey
		for _, prior := range p.Places {
			if slices.Contains(prior.Fold, key) {
				return nil
			}
		}
		fold = append(fold, key)
	}
	sample, err := e.placeSample(member.gear, member.metrics)
	if err != nil {
		return err
	}
	unit := "percent"
	if diff.absolute {
		unit = "dps"
	}
	p.Places = append(p.Places, supportingPlace{Row: member.row, Member: member.gear[slot].ItemKey, Fold: fold, Sample: sample, Shared: min(len(candidate.iterations), sample.Samples), Gain: diff.gap, Margin: diff.margin, Unit: unit})
	return nil
}
