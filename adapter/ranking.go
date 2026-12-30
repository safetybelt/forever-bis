package adapter

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

type (
	EquipmentSpec = proto.EquipmentSpec
	ItemSpec      = proto.ItemSpec
	RankMetric    = proto.PrecisionMetric
)

const (
	RankDPS = proto.PrecisionMetric_PrecisionMetricDps
	RankTPS = proto.PrecisionMetric_PrecisionMetricTps
	RankTMI = proto.PrecisionMetric_PrecisionMetricTmi
)

// Estimate measures a sim metric. Error95 is the approximate 95% confidence
// half-width in the metric's units. Zero Samples marks an unavailable metric.
type Estimate struct {
	Mean, Error95 float64
	Samples       int32
}

type RankMetrics struct {
	DPS, TPS, TMI Estimate
	ChanceOfDeath float64
	SecondsOOM    float64
}

type BulkDPSRow struct {
	Index int
	DPS   Estimate
}

func (s *SimulationSession) bulkBudget() int64 { return int64(s.MaxCall / s.BulkPerIteration) }

// BulkNeedsChunks reports whether one ranking exceeds the active session's
// per-call budget, using the same estimate as RankBulkDPS.
func BulkNeedsChunks(candidates, finalists int, targetErrorPct float64) bool {
	return currentSession.Load().needsChunks(candidates, finalists, targetErrorPct)
}

func (s *SimulationSession) needsChunks(candidates, finalists int, targetErrorPct float64) bool {
	return s != nil && s.BulkPerIteration > 0 && plannedBulkIterations(candidates, finalists, bulkFinalIterations(targetErrorPct)) > s.bulkBudget()
}

// RankBulkDPS passes complete gear sets to upstream's DPS ranker. Indices
// refer to gear in the input slice, which excludes the bulk baseline row.
func RankBulkDPS(scenario string, settings *Settings, gear []*EquipmentSpec, finalists int32, targetErrorPct float64) ([]BulkDPSRow, error) {
	if s := currentSession.Load(); s.needsChunks(len(gear), int(finalists), targetErrorPct) {
		budget := s.bulkBudget()
		run := bulkRunner(nativeBulk)
		// The same settings, reference, precision and scenario seed apply to every
		// chunk in this call. Custom databases and healing presims use native bulk.
		if (s.Stage == "alternatives" || s.Stage == "promoted prior alternatives") &&
			settings.Player.GetDatabase() == nil && settings.Player.GetHealingModel() == nil {
			cache := newRankingSamples(simulateRankingBlock)
			defer cache.release()
			run = cache.run
		}
		return chunkedRanking(gear, int(finalists), budget, bulkFinalIterations(targetErrorPct), func(chunk []*EquipmentSpec) ([]BulkDPSRow, error) {
			return rankBulk(scenario, settings, chunk, finalists, targetErrorPct, run)
		})
	}

	return rankBulk(scenario, settings, gear, finalists, targetErrorPct, nativeBulk)
}

func rankBulk(scenario string, settings *Settings, gear []*EquipmentSpec, finalists int32, targetErrorPct float64, run bulkRunner) ([]BulkDPSRow, error) {
	base := SoloRaidRequest(settings, 0)
	base.SimOptions.Precision = &proto.SimPrecision{TargetErrorPct: targetErrorPct}
	request := &BulkSimRequest{BaseRequest: base, TopResults: finalists}
	for i, equipment := range gear {
		request.Candidates = append(request.Candidates, &proto.BulkGearCandidate{Index: int32(i), Gear: equipment})
	}
	result := cachedBulkSim(scenario, request, run)
	if failure := result.GetError(); failure != nil {
		return nil, fmt.Errorf("bulk sim: %s", failure.GetMessage())
	}
	rows := make([]BulkDPSRow, 0, len(result.GetTopResults()))
	for _, row := range result.GetTopResults() {
		index := int(row.GetCandidateIndex())
		dps := estimate(row.GetDpsMetrics())
		if index < 0 || index >= len(gear) || dps.Samples == 0 {
			return nil, fmt.Errorf("bulk sim: invalid result for candidate %d", index)
		}
		rows = append(rows, BulkDPSRow{Index: index, DPS: dps})
	}
	if len(gear) > 0 && len(rows) == 0 {
		return nil, fmt.Errorf("bulk sim: no candidate results")
	}
	return rows, nil
}

// SimulateLoadout runs one candidate with fixed iterations, or uses iterations
// as the cap when a positive target error is supplied.
func SimulateLoadout(scenario string, settings *Settings, gear *EquipmentSpec, metric RankMetric, iterations int32, targetErrorPct float64) (RankMetrics, error) {
	m, err := simulateLoadout(scenario, settings, gear, metric, iterations, targetErrorPct, false)
	return m.RankMetrics, err
}

// DPSMeasurement retains DPS in seed order for paired gear and race comparisons.
type DPSMeasurement struct {
	Work   CallEvent `json:"-"`
	Origin SampleOrigin
	RankMetrics
	Iterations                   []float64
	TPSIterations, TMIIterations []float64
}

func MeasureDPS(scenario string, settings *Settings, gear *EquipmentSpec, iterations int32, targetErrorPct float64) (DPSMeasurement, error) {
	return simulateLoadout(scenario, settings, gear, RankDPS, iterations, targetErrorPct, true)
}

func simulateLoadout(scenario string, settings *Settings, gear *EquipmentSpec, metric RankMetric, iterations int32, targetErrorPct float64, paired bool) (DPSMeasurement, error) {
	request := finalLoadoutRequest(settings, gear, metric, iterations, targetErrorPct, paired)
	var origin SampleOrigin
	var work CallEvent
	if s := currentSession.Load(); s != nil {
		previous := s.Observe
		s.Observe = func(event CallEvent) {
			work = event
			if event.Hit {
				work.Seconds = 0
			} else {
				work.Seconds = s.lastDuration.Seconds()
			}
			if previous != nil {
				previous(event)
			}
		}
		defer func() { s.Observe = previous }()
	}
	result := raidSim(scenario, request, &origin)
	if failure := result.GetError(); failure != nil {
		return DPSMeasurement{Work: work}, fmt.Errorf("raid sim: %s", failure.GetMessage())
	}
	raid := result.GetRaidMetrics()
	parties := raid.GetParties()
	if len(parties) != 1 || len(parties[0].GetPlayers()) != 1 || parties[0].GetPlayers()[0] == nil {
		return DPSMeasurement{Work: work}, fmt.Errorf("raid sim: missing solo player metrics")
	}
	unit := parties[0].GetPlayers()[0]
	values := raid.GetDps().GetAllValues()
	if paired && (len(values) < 2 || len(values) != int(raid.GetDps().GetAggregatorData().GetN())) {
		return DPSMeasurement{Work: work}, fmt.Errorf("raid sim: incomplete paired DPS sample (%d values)", len(values))
	}
	return DPSMeasurement{Work: work, Origin: origin, Iterations: values, TPSIterations: unit.GetThreat().GetAllValues(), TMIIterations: unit.GetTmi().GetAllValues(), RankMetrics: RankMetrics{
		DPS: estimate(raid.GetDps()), TPS: estimate(unit.GetThreat()), TMI: estimate(unit.GetTmi()),
		ChanceOfDeath: unit.GetChanceOfDeath(), SecondsOOM: unit.GetSecondsOomAvg(),
	}}, nil
}

// FinalRequest reconstructs the seeded request behind an ordinary final measurement.
func FinalRequest(scenario string, settings *Settings, metric RankMetric, iterations int32, targetErrorPct float64, paired bool) *RaidSimRequest {
	request := finalLoadoutRequest(settings, settings.Player.Equipment, metric, iterations, targetErrorPct, paired)
	request.SimOptions = seededOptions(scenario, request.SimOptions)
	return request
}

func finalLoadoutRequest(settings *Settings, gear *EquipmentSpec, metric RankMetric, iterations int32, targetErrorPct float64, paired bool) *RaidSimRequest {
	request := loadoutRequest(settings, gear, iterations)
	request.SimOptions.SaveAllValues = paired
	if targetErrorPct > 0 {
		request.SimOptions.Precision = &proto.SimPrecision{Metric: metric, TargetErrorPct: targetErrorPct}
	}
	return request
}

func loadoutRequest(settings *Settings, gear *EquipmentSpec, iterations int32) *RaidSimRequest {
	request := SoloRaidRequest(settings, iterations)
	player := pb.CloneOf(settings.Player)
	player.Equipment = gear
	if consumes := player.GetConsumables(); consumes != nil {
		consumes.MhImbueId = fitStone(gear, MainHand, consumes.MhImbueId)
		consumes.OhImbueId = fitStone(gear, OffHand, consumes.OhImbueId)
	}
	request.Raid.Parties[0].Players[0] = player
	return request
}

var weaponTypesByID = sync.OnceValue(func() map[int32]proto.WeaponType {
	items := LoadItemDatabase().GetItems()
	types := make(map[int32]proto.WeaponType, len(items))
	for _, item := range items {
		types[item.GetId()] = item.GetWeaponType()
	}
	return types
})

func fitStone(gear *EquipmentSpec, hand ItemSlot, imbue int32) int32 {
	if imbue != core.DenseWeightstoneID && imbue != core.DenseSharpeningStoneID {
		return imbue
	}
	items := gear.GetItems()
	if int(hand) >= len(items) || items[hand].GetId() == 0 {
		return 0
	}
	weaponType, ok := weaponTypesByID()[items[hand].GetId()]
	if !ok {
		return 0
	}
	switch {
	case slices.Contains(core.BluntWeaponTypes, weaponType):
		return core.DenseWeightstoneID
	case slices.Contains(core.SharpWeaponTypes, weaponType):
		return core.DenseSharpeningStoneID
	default:
		return 0
	}
}

func estimate(metric *proto.DistributionMetrics) Estimate {
	n, mean, deviation := metric.GetAggregatorData().GetN(), metric.GetAvg(), metric.GetStdev()
	if n < 2 || math.IsNaN(mean) || math.IsInf(mean, 0) || math.IsNaN(deviation) || math.IsInf(deviation, 0) {
		return Estimate{}
	}
	return Estimate{Mean: mean, Error95: 1.96 * (deviation / math.Sqrt(float64(n-1))), Samples: n}
}

// The historical typical finalist used 10k iterations at 0.1%. Sampling cost
// scales inversely with squared precision until the upstream result floor.
func bulkFinalIterations(pct float64) int64 {
	if pct <= 0 {
		return bulk.BulkRankingTopResultIterations
	}
	ratio := 0.1 / pct
	typical := bulk.BulkRankingTopResultIterations * ratio * ratio
	return int64(min(max(typical, bulk.BulkRankingResultFloorIterations), bulk.BulkRankingMaxIterations))
}
func plannedBulkIterations(n, m int, final int64) int64 {
	return 380*int64(n) + final*int64(min(n, m)+1)
}

// Rank equally sized, deterministically ordered chunks, preserving original
// indices. Repeat over their finalists until the union fits a single call.
func chunkedRanking(gear []*EquipmentSpec, m int, budget, final int64, rank func([]*EquipmentSpec) ([]BulkDPSRow, error)) ([]BulkDPSRow, error) {
	capacity := int((budget - int64(m+1)*final) / 380)
	if m < 1 || capacity <= m {
		return nil, fmt.Errorf("bulk estimate cannot fit %d finalists and a challenger in %d iterations", m, budget)
	}
	indices := make([]int, len(gear))
	for i := range indices {
		indices[i] = i
	}
	compare := func(i, j int) int {
		return slices.CompareFunc(gear[i].GetItems(), gear[j].GetItems(), func(a, b *ItemSpec) int {
			return cmp.Or(cmp.Compare(a.GetId(), b.GetId()), cmp.Compare(a.GetRandomSuffix(), b.GetRandomSuffix()), cmp.Compare(a.GetEnchant(), b.GetEnchant()))
		})
	}
	for {
		slices.SortStableFunc(indices, compare)
		var survivors []int
		for group := range slices.Chunk(indices, capacity) {
			chunk := make([]*EquipmentSpec, len(group))
			for i, index := range group {
				chunk[i] = gear[index]
			}
			rows, err := rank(chunk)
			if err != nil {
				return nil, err
			}
			for i, r := range rows {
				rows[i].Index = group[r.Index]
				survivors = append(survivors, rows[i].Index)
			}
			if len(indices) <= capacity {
				return rows, nil
			}
		}
		indices = survivors
	}
}
