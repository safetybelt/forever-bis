package search

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

// The context is a deterministic, seeded RaidSimRequest with just its two
// equipment entries cleared. In particular, its effective imbues are retained.
// Restoring the ordered hands reproduces the request identified by the record key.
type WeaponPartners struct {
	Version        int                          `json:"version"`
	Mode           string                       `json:"mode"`
	UpstreamCommit string                       `json:"upstream_commit"`
	Profile        string                       `json:"profile"`
	Scenario       string                       `json:"scenario"`
	Objective      string                       `json:"objective"`
	Reference      string                       `json:"reference"`
	Contexts       map[string][]byte            `json:"contexts"`
	MainHands      map[string][]string          `json:"main_hands"`
	OffHands       map[string][]string          `json:"off_hands"`
	FinalCounts    map[string]int               `json:"final_counts"`
	Records        map[string]WeaponMeasurement `json:"records"`
}

type MeasuredHand struct {
	ID           int32                `json:"id"`
	Suffix       int32                `json:"suffix"`
	Enchant      int32                `json:"enchant"`
	Restrictions []pool.Restriction   `json:"restrictions,omitempty"`
	Sources      []adapter.ItemSource `json:"sources,omitempty"`
}

// Delta and Error95 are in percent unless Absolute is set. DPS uses the
// shared seed prefix; tank comparisons use the recorded objective estimates.
type WeaponComparison struct {
	CandidateMean float64 `json:"candidate_mean"`
	ReferenceMean float64 `json:"reference_mean"`
	Delta         float64 `json:"delta"`
	Error95       float64 `json:"error95"`
	Absolute      bool    `json:"absolute,omitempty"`
	PairedSamples int     `json:"paired_samples,omitempty"`
}

type WeaponMeasurement struct {
	MainHand    MeasuredHand     `json:"main_hand"`
	OffHand     MeasuredHand     `json:"off_hand"`
	Style       string           `json:"style"`
	Context     string           `json:"context"`
	Metrics     Metrics          `json:"metrics"`
	Comparison  WeaponComparison `json:"comparison"`
	Constraints *TankConstraints `json:"constraints,omitempty"`
}

func (h MeasuredHand) piece() piece {
	return piece{ItemKey: pool.ItemKey{ID: h.ID, SuffixID: h.Suffix}, enchant: h.Enchant}
}

func (e *engine) capturedHand(slot adapter.ItemSlot, p piece) MeasuredHand {
	hand := MeasuredHand{ID: p.ID, Suffix: p.SuffixID, Enchant: p.enchant}
	if item := e.all.items[slot][p.ItemKey]; item != nil {
		hand.Restrictions, hand.Sources = item.Restrictions, item.Sources
	}
	return hand
}

// Only a direct final response can enter this map. In particular, record-twin
// substitutions in the ordinary measurement cache never become witnesses.
type weaponFinal struct {
	measurement
	constraints *TankConstraints
}

func (s tankSearch) weaponEligible(m weaponFinal) bool {
	c := m.constraints
	if c == nil || !c.CritImmune || c.TPSShortfall != nil || c.TMIExcess != nil || m.metrics.TMI == nil || m.metrics.ChanceOfDeath == nil || m.metrics.TPS.Samples <= 0 || m.metrics.TMI.Samples <= 0 {
		return false
	}
	if floor := s.evidence.TPSMin; floor != nil {
		return c.TMIMax == nil && c.TPSMin != nil && *c.TPSMin == *floor && c.TPSRule == s.evidence.TPSRule && m.metrics.TPS.Mean >= *floor
	}
	ceiling := s.evidence.TMIMax
	return ceiling != nil && c.TPSMin == nil && c.TMIMax != nil && *c.TMIMax == *ceiling && c.TMIMarginPct != nil && s.evidence.TMIMarginPct != nil && *c.TMIMarginPct == *s.evidence.TMIMarginPct && m.metrics.TMI.Mean <= *ceiling
}

func (e *engine) weaponComparison(m, ref weaponFinal) (WeaponComparison, bool) {
	if e.tank == nil {
		n := min(len(m.metrics.iterations), len(ref.metrics.iterations))
		if n < 2 || m.metrics.scenario != e.id || ref.metrics.scenario != e.id {
			return WeaponComparison{}, false
		}
		var candidate, reference float64
		for i := range n {
			candidate += m.metrics.iterations[i]
			reference += ref.metrics.iterations[i]
		}
		d := pairedDifference(m.metrics.iterations, ref.metrics.iterations)
		return WeaponComparison{CandidateMean: candidate / float64(n), ReferenceMean: reference / float64(n), Delta: d.gap, Error95: d.margin, Absolute: d.absolute, PairedSamples: n}, true
	}
	if !e.tank.weaponEligible(m) || !e.tank.weaponEligible(ref) {
		return WeaponComparison{}, false
	}
	a, b := m.metrics.TPS, ref.metrics.TPS
	if e.tank.evidence.TPSMin != nil {
		a, b = *m.metrics.TMI, *ref.metrics.TMI
	}
	delta, margin := a.Mean-b.Mean, math.Hypot(a.Error95, b.Error95)
	if b.Mean == 0 {
		return WeaponComparison{CandidateMean: a.Mean, ReferenceMean: b.Mean, Delta: delta, Error95: margin, Absolute: true}, true
	}
	return WeaponComparison{CandidateMean: a.Mean, ReferenceMean: b.Mean, Delta: 100 * delta / b.Mean, Error95: 100 * margin / b.Mean}, true
}

func (e *engine) captureWeapons(winner loadout, pin, profile string) *WeaponPartners {
	ref, exact := e.weaponFinals[winner]
	if pin == "" || profile == "" || !exact {
		return nil
	}
	out := WeaponPartners{Version: 1, Mode: "capture", Profile: profile, Scenario: e.id, UpstreamCommit: pin, Objective: "dps", Contexts: map[string][]byte{}, Records: map[string]WeaponMeasurement{}}
	metric, precision := adapter.RankDPS, e.cfg.TargetErrorPct
	if e.tank != nil {
		metric = e.tank.metric()
		out.Objective = TankThreatTarget
		if e.tank.evidence.TPSMin != nil {
			out.Objective = TankSurvivalTarget
			precision = e.cfg.TMITargetErrorPct
		}
	}
	for g, m := range e.weaponFinals {
		armor := g
		armor[adapter.MainHand], armor[adapter.OffHand] = winner[adapter.MainHand], winner[adapter.OffHand]
		if armor != winner || g[adapter.MainHand].ID == 0 || !e.all.legal(g, e.limit) {
			continue
		}
		comparison, ok := e.weaponComparison(m, ref)
		if !ok {
			continue
		}
		settings := withGear(e.base, g, m.pair)
		req := adapter.FinalRequest(e.id, settings, metric, e.cfg.MaxIterations, precision, e.tank == nil)
		marshal := pb.MarshalOptions{Deterministic: true}
		data, err := marshal.Marshal(req)
		if err != nil {
			continue
		}
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		gear := req.Raid.Parties[0].Players[0].Equipment
		gear.Items[adapter.MainHand], gear.Items[adapter.OffHand] = &adapter.ItemSpec{}, &adapter.ItemSpec{}
		data, err = marshal.Marshal(req)
		if err != nil {
			continue
		}
		context := fmt.Sprintf("%x", sha256.Sum256(data))
		out.Contexts[context] = data
		style := "pair"
		if e.twoHand(g) {
			style = "two_hand"
		} else if g[adapter.OffHand].ID == 0 {
			style = "main_hand_only"
		}
		out.Records[id] = WeaponMeasurement{Style: style, MainHand: e.capturedHand(adapter.MainHand, g[adapter.MainHand]), OffHand: e.capturedHand(adapter.OffHand, g[adapter.OffHand]), Context: context, Metrics: m.metrics, Comparison: comparison, Constraints: m.constraints}
		if g == winner {
			out.Reference = id
		}
	}
	if out.Reference == "" {
		return nil
	}
	out.indexHands()
	return &out
}

func (out *WeaponPartners) indexHands() {
	out.MainHands, out.OffHands = map[string][]string{}, map[string][]string{}
	out.FinalCounts = map[string]int{}
	for _, id := range slices.Sorted(maps.Keys(out.Records)) {
		r := out.Records[id]
		mh := fmt.Sprintf("%d/%d", r.MainHand.ID, r.MainHand.Suffix)
		out.MainHands[mh] = append(out.MainHands[mh], id)
		if r.OffHand.ID != 0 {
			oh := fmt.Sprintf("%d/%d", r.OffHand.ID, r.OffHand.Suffix)
			out.OffHands[oh] = append(out.OffHands[oh], id)
		}
		out.FinalCounts[r.Style]++
	}
}

// Rebind serialized rows to the build actually being composed. A dangling
// context, different non-hand item, or changed list floor drops just that row.
// Losing the overall reference invalidates every comparison in the collection.
func (out *WeaponPartners) verified(s config.Scenario, b config.TalentBuild, best Set, objective string) *WeaponPartners {
	if out == nil || b.Settings.GetPlayer() == nil || out.Version != 1 || out.Mode != "capture" || out.Scenario != s.Spec+"/"+b.ID || out.Objective != objective || out.Profile != s.FightProfileVersion || out.UpstreamCommit != s.FightProfileProvenance.UpstreamCommit {
		return nil
	}
	ref, ok := out.Records[out.Reference]
	winner, err := loadoutFromSet(best)
	if !ok || err != nil || ref.Metrics.DPS != best.Metrics.DPS || ref.Metrics.TPS != best.Metrics.TPS {
		return nil
	}
	if objective != "dps" && (best.Constraints == nil || best.Metrics.TMI == nil || ref.Metrics.TMI == nil || *ref.Metrics.TMI != *best.Metrics.TMI) {
		return nil
	}
	metric := adapter.RankDPS
	switch objective {
	case TankSurvivalTarget:
		metric = adapter.RankTMI
	case TankThreatTarget:
		metric = adapter.RankTPS
	}
	contexts := map[string]*adapter.RaidSimRequest{}
	for id, data := range out.Contexts {
		var request adapter.RaidSimRequest
		if fmt.Sprintf("%x", sha256.Sum256(data)) != id || pb.Unmarshal(data, &request) != nil {
			continue
		}
		parties := request.GetRaid().GetParties()
		if len(parties) != 1 || len(parties[0].GetPlayers()) != 1 || parties[0].Players[0] == nil {
			continue
		}
		contexts[id] = &request
	}
	reference := contexts[ref.Context]
	if reference == nil {
		return nil
	}
	used := map[string]bool{}
	for id, row := range out.Records {
		req := contexts[row.Context]
		if req == nil || !pb.Equal(req.SimOptions, reference.SimOptions) {
			delete(out.Records, id)
			continue
		}
		player := req.Raid.Parties[0].Players[0]
		g := winner
		g[adapter.MainHand], g[adapter.OffHand] = row.MainHand.piece(), row.OffHand.piece()
		settings := withGear(b.Settings, g, professions{player.Profession1, player.Profession2})
		settings.Player.Race = s.DefaultRace
		opts := req.GetSimOptions()
		expected := adapter.FinalRequest(out.Scenario, settings, metric, opts.GetIterations(), opts.GetPrecision().GetTargetErrorPct(), objective == "dps")
		marshal := pb.MarshalOptions{Deterministic: true}
		data, err := marshal.Marshal(expected)
		if err != nil || id != fmt.Sprintf("%x", sha256.Sum256(data)) {
			delete(out.Records, id)
			continue
		}
		if id == out.Reference {
			link, err := adapter.SimLink(s.UpstreamDirectory, settings)
			if err != nil || g != winner || link != best.WowsimsLink {
				return nil
			}
		}
		equipment := expected.Raid.Parties[0].Players[0].Equipment
		equipment.Items[adapter.MainHand], equipment.Items[adapter.OffHand] = &adapter.ItemSpec{}, &adapter.ItemSpec{}
		if !pb.Equal(expected, req) {
			delete(out.Records, id)
			continue
		}
		if objective == "dps" {
			if row.Constraints != nil || row.Comparison.PairedSamples < 2 || row.Comparison.PairedSamples != int(min(row.Metrics.DPS.Samples, ref.Metrics.DPS.Samples)) {
				delete(out.Records, id)
				continue
			}
		} else if !(tankSearch{evidence: *best.Constraints}).weaponEligible(weaponFinal{measurement: measurement{metrics: row.Metrics}, constraints: row.Constraints}) {
			delete(out.Records, id)
			continue
		}
		used[row.Context] = true
	}
	if _, ok := out.Records[out.Reference]; !ok {
		return nil
	}
	maps.DeleteFunc(out.Contexts, func(id string, _ []byte) bool { return !used[id] })
	out.indexHands()
	return out
}
