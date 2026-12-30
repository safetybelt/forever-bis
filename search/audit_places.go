package search

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"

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
	if m.auditRequestID != "" {
		request = m.auditRequestID
	}
	return sampleReference(request, g, m), err
}

func sampleReference(request string, g loadout, m Metrics) placeSample {
	// Hash the ordered float64 prefix in little-endian form so the record
	// independently identifies the actual observations used for the verdict.
	block := make([]byte, 0, len(m.iterations)*8)
	for _, v := range m.iterations {
		block = binary.LittleEndian.AppendUint64(block, math.Float64bits(v))
	}
	return placeSample{Request: request, Origin: m.sampleOrigin, Samples: len(m.iterations), Block: fmt.Sprintf("%x", sha256.Sum256(block)), Gear: g.equipment()}
}

func (e *engine) slotMetrics(g loadout, slot adapter.ItemSlot) (Metrics, error) {
	m, err := e.objectiveMetrics(g)
	if err != nil || !e.currentEvidence || slot != adapter.MainHand && slot != adapter.OffHand {
		return m, err
	}
	if e.cfg.TargetErrorPct > 0 && !(m.DPS.Error95 <= m.DPS.Mean*e.cfg.TargetErrorPct/100) {
		return m, fmt.Errorf("weapon sample block exceeds %.4g%% precision target (%d samples)", e.cfg.TargetErrorPct, m.DPS.Samples)
	}
	return m, nil
}

func (e *engine) supportedOmission(slot adapter.ItemSlot, g loadout, candidate Metrics, folds *auditFolds, places []measuredCutoff) (groupDisposition, error) {
	challenger, err := e.placeSample(g, candidate)
	if err != nil {
		return groupDisposition{}, err
	}
	p := placeProof{Quota: len(places), Challenger: challenger}
	for _, member := range places {
		diff := pairedDifference(member.metrics.iterations, candidate.iterations)
		sample, err := e.placeSample(member.gear, member.metrics)
		if err != nil {
			return groupDisposition{}, err
		}
		unit := "percent"
		if diff.absolute {
			unit = "dps"
		}
		p.Places = append(p.Places, supportingPlace{Row: member.row, Member: member.gear[slot].ItemKey, Fold: folds.members(member.row), Sample: sample, Shared: min(len(candidate.iterations), sample.Samples), Gain: diff.gap, Margin: diff.margin, Unit: unit})
	}
	return groupDisposition{Status: "resolved", Reason: "distinct published places beat challenger", Comparator: "supporting_places", Proof: &p}, nil
}
