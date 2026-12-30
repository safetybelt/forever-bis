package adapter

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
)

// SurvivalRounds belongs to one synchronous halving call. As in chunked
// DPS ranking, lane indices are local; identify equipment by its request.
type SurvivalRounds struct {
	Initial  int32
	prefixes map[string]*survivalPrefix
}

// Context identifies the complete unshifted request, including pin and base
// seed. The .sim key also binds the shifted request and iteration count.
type survivalRangeID struct {
	Context      string
	Start, Count int32
}

type survivalPrefix struct{ tmi, threat []float64 }

func (p *survivalPrefix) deliver(start int, tmi, threat []float64) error {
	if start < 0 || start > len(p.tmi) || len(tmi) == 0 || len(tmi) != len(threat) {
		return fmt.Errorf("incomplete survival range at %d", start)
	}
	overlap := min(len(p.tmi)-start, len(tmi))
	for i := range overlap {
		if math.Float64bits(p.tmi[start+i]) != math.Float64bits(tmi[i]) || math.Float64bits(p.threat[start+i]) != math.Float64bits(threat[i]) {
			return fmt.Errorf("conflicting survival sample at %d", start+i)
		}
	}
	p.tmi = append(p.tmi, tmi[overlap:]...)
	p.threat = append(p.threat, threat[overlap:]...)
	return nil
}

// Sum each observation in the same order as a single raid. Combining two
// rounded block means can move the provisional TPS bound by one float.
func orderedEstimate(values []float64) Estimate {
	var sum, squares float64
	for _, v := range values {
		sum += v
		squares += v * v
	}
	n := float64(len(values))
	mean := sum / n
	return estimate(&proto.DistributionMetrics{Avg: mean, Stdev: math.Sqrt(squares/n - float64(mean*mean)), AggregatorData: &proto.AggregatorData{N: int32(len(values))}})
}

// Measure supplies only the two metrics consumed by the survival fixed stage.
func (r *SurvivalRounds) Measure(id string, settings *Settings, gear *EquipmentSpec, budget int32) (RankMetrics, error) {
	req := finalLoadoutRequest(settings, gear, RankTMI, budget, 0, false)
	req.SimOptions = seededOptions(id, req.SimOptions)
	session := currentSession.Load()
	identity := &SimIdentity{}
	namespace := "survival-range-v1/" + id
	if session != nil {
		if session.UpstreamPin == "" {
			// An unpinned disk session cannot establish the identity of a range.
			return SimulateLoadout(id, settings, gear, RankTMI, budget, 0)
		}
		identity = session.Identity
		namespace += "/" + session.UpstreamPin
		// An ordinary aggregate is still an exact answer for that budget.
		key, err := identity.key("raid", req)
		if err != nil {
			return RankMetrics{}, err
		}
		if _, err := os.Stat(filepath.Join(session.Directory, key+".sim")); err == nil {
			return SimulateLoadout(id, settings, gear, RankTMI, budget, 0)
		} else if !errors.Is(err, os.ErrNotExist) {
			return RankMetrics{}, err
		}
	}
	if r.Initial < 1 || budget < r.Initial {
		return RankMetrics{}, fmt.Errorf("invalid survival round %d/%d", r.Initial, budget)
	}
	req.SimOptions.SaveAllValues = true
	req.SimOptions.Iterations = 0
	key, err := identity.key(namespace, req)
	if err != nil {
		return RankMetrics{}, err
	}
	if r.prefixes == nil {
		r.prefixes = map[string]*survivalPrefix{}
	}
	prefix := r.prefixes[key]
	if prefix == nil {
		prefix = &survivalPrefix{}
		r.prefixes[key] = prefix
	}
	baseSeed := req.SimOptions.RandomSeed
	for start := int32(len(prefix.tmi)); start < budget; start = int32(len(prefix.tmi)) {
		count := min(max(start, r.Initial), budget-start)
		setSampleRange(req, baseSeed, int64(start), count)
		// Bind the shifted request to the complete unshifted context as well.
		result, err := cachedCallInNamespace("raid", key, req, &RaidSimResult{}, int64(count), survivalBlock, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) }, nil, &survivalRangeID{key, start, count})
		if err != nil {
			return RankMetrics{}, err
		}
		if result.Error != nil {
			return RankMetrics{}, fmt.Errorf("survival range: %s", result.Error.Message)
		}
		unit := survivalPlayer(result)
		if result.IterationsDone != count || len(unit.GetTmi().GetAllValues()) != int(count) || len(unit.GetThreat().GetAllValues()) != int(count) {
			return RankMetrics{}, fmt.Errorf("incomplete survival range [%d,%d)", start, start+count)
		}
		if err := prefix.deliver(int(start), unit.Tmi.AllValues, unit.Threat.AllValues); err != nil {
			return RankMetrics{}, err
		}
	}
	return RankMetrics{TMI: orderedEstimate(prefix.tmi[:budget]), TPS: orderedEstimate(prefix.threat[:budget])}, nil
}

func survivalPlayer(result *RaidSimResult) *proto.UnitMetrics {
	parties := result.GetRaidMetrics().GetParties()
	if len(parties) != 1 || len(parties[0].GetPlayers()) != 1 {
		return nil
	}
	return parties[0].Players[0]
}

func survivalBlock(req *RaidSimRequest) *RaidSimResult {
	result := core.RunRaidSim(req)
	if result.Error != nil {
		return result
	}
	unit := survivalPlayer(result)
	tmi, threat := unit.GetTmi().GetAllValues(), unit.GetThreat().GetAllValues()
	if result.IterationsDone != req.SimOptions.Iterations || len(tmi) != int(result.IterationsDone) || len(threat) != len(tmi) {
		return &RaidSimResult{Error: &proto.ErrorOutcome{Message: "missing survival iteration samples"}}
	}
	return compactSurvivalBlock(tmi, threat)
}

func compactSurvivalBlock(tmi, threat []float64) *RaidSimResult {
	// Retain only the two packed double arrays in the ordinary compressed,
	// checksummed checkpoint envelope. Each suffix is stored once.
	player := &proto.UnitMetrics{Tmi: &proto.DistributionMetrics{AllValues: tmi}, Threat: &proto.DistributionMetrics{AllValues: threat}}
	return &RaidSimResult{IterationsDone: int32(len(tmi)), RaidMetrics: &proto.RaidMetrics{Parties: []*proto.PartyMetrics{{Players: []*proto.UnitMetrics{player}}}}}
}
