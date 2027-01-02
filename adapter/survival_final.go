package adapter

import (
	"math"
	"os"
	"path/filepath"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

// readAnswer only inspects ordinary entries from the current logical run and pin.
// In particular, a miss or corrupt entry cannot dispatch, repair or touch the cache.
func (s *SimulationSession) readAnswer(kind string, req, answer pb.Message) bool {
	key, err := s.Identity.key(kind, req)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.Directory, key+".sim"))
	if err != nil {
		return false
	}
	h, _, err := decodeEntry(data, key, answer)
	return err == nil && h.SurvivalRange == nil && h.ExecutionID != "" &&
		h.Origin.Matches(s.LogicalRun, s.UpstreamPin) && h.Created == h.Origin.WorkflowRun
}

// CachedSurvivalFinal looks up both equipped stats and the ordinary aggregate
// final. The booleans report crit immunity and whether both answers are valid.
func CachedSurvivalFinal(id string, settings *Settings, cap int32, target float64) (RankMetrics, bool, bool) {
	s := currentSession.Load()
	if s == nil || s.Identity == nil || s.Identity.Fingerprint == "" || s.LogicalRun == "" || s.UpstreamPin == "" {
		return RankMetrics{}, false, false
	}
	req := FinalRequest(id, settings, RankTMI, cap, target, false)
	stats := &proto.ComputeStatsResult{}
	if !s.readAnswer("stats", gearStatsRequest(req), stats) {
		return RankMetrics{}, false, false
	}
	player, err := statsPlayer(stats)
	if err != nil {
		return RankMetrics{}, false, false
	}
	immune, err := raidBossCritImmune(player)
	raid := &RaidSimResult{}
	if err != nil || !s.readAnswer("raid", req, raid) || raid.GetError() != nil {
		return RankMetrics{}, false, false
	}
	unit := survivalPlayer(raid)
	n := raid.GetIterationsDone()
	m := RankMetrics{TPS: estimate(unit.GetThreat()), TMI: estimate(unit.GetTmi())}
	valid := func(e Estimate) bool {
		return e.Samples == n && e.Mean >= 0 && e.Error95 >= 0 && !math.IsInf(e.Error95, 0)
	}
	ok := n >= 2 && n <= cap && valid(m.TMI) && valid(m.TPS)
	return m, immune, ok
}
