package search

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

type contender struct {
	gear  loadout
	score float64
}

type engine struct {
	progress        *survivalProgress
	singletons      *singletonCoverage
	profile         string
	auditRun        string
	currentEvidence bool
	precisionDir    string
	auditSamples    map[string]auditSample
	auditCache      map[loadout]Metrics
	sampled         map[loadout]Metrics
	rankedWeapons   map[loadout]bool
	journal         func(any)
	admitted        map[adapter.ItemSlot][]*pool.Item
	finalPolicy     bool
	history         map[string][]priorAlternative
	tank            *tankSearch
	prior           *Metrics
	priorStats      *PriorComparison
	finishOffHand   func([]swapResult) ([]swapResult, error)
	floors          map[floorKey]Metrics
	openingPolicy   *config.SearchPolicy
	openingScreen   *engine
	passCounts      []AlternativesPassCounts
	cooldownFloors  map[adapter.ItemSlot]Metrics
	upstreamPin     string
	refineFinalists *[]contender
	limitCheck      *Check
	directory       string
	selection       config.Alternatives
	screened        map[adapter.ItemSlot]map[pool.ItemKey]bool
	policy          *config.SearchPolicy
	effects         map[adapter.ItemSlot][]int32
	variants        map[adapter.ItemSlot]map[int32][]int32
	partners        map[adapter.ItemSlot][]piece
	handEnchants    map[adapter.ItemSlot]map[pool.ItemKey]int32
	bestPair        loadout
	hands           map[adapter.ItemSlot][]*pool.Item
	id              string
	base            *adapter.Settings
	all             *catalog
	cfg             config.Ranking
	weights         adapter.GearWeights
	selected        pool.Pool
	limit           bonusLimit
	weaponFinals    map[loadout]weaponFinal
	measured        map[loadout]measurement
	sims            simulations
}

type simulations interface {
	bulk(rank.Bulk, []*adapter.EquipmentSpec) ([]rank.Result, error)
	loadout(string, *adapter.Settings, config.Ranking) (adapter.DPSMeasurement, error)
}

type buildSimulations interface {
	tankOps() tankOps
	simulations
	weights(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error)
}

type liveSimulations struct{}

func (liveSimulations) weights(id string, settings *adapter.Settings, iterations int32, stats []adapter.GearStats) (adapter.MetricWeights, error) {
	return adapter.MeasureGearWeights(id, settings, iterations, stats)
}

func (liveSimulations) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	return r.Rank(gear, rank.DPS, rank.Constraints{})
}

func (liveSimulations) loadout(id string, settings *adapter.Settings, cfg config.Ranking) (adapter.DPSMeasurement, error) {
	return adapter.MeasureDPS(id, settings, settings.Player.Equipment, cfg.MaxIterations, cfg.TargetErrorPct)
}

func (e *engine) pair(g loadout) (professions, bool) {
	p := e.base.Player
	return e.all.professions(g, professions{p.Profession1, p.Profession2})
}

// Each bulk request shares one player. Merge its finalists with the other
// profession groups before choosing the global finalists.
func (e *engine) rank(gear []loadout) ([]contender, error) {
	return e.rankWith(gear, e.cfg.Finalists)
}

func (e *engine) rankWith(gear []loadout, count int32) ([]contender, error) {
	cfg := e.cfg
	cfg.Finalists = count
	if e.policy != nil {
		cfg.TargetErrorPct = e.policy.Search.ScreenErrorPct
	}
	groups, order := e.groupLoadouts(gear)
	if e.tank != nil {
		return e.tank.screen(e, groups, order, cfg)
	}
	var results []contender
	for _, pair := range order {
		candidates := groups[pair]
		input := make([]*adapter.EquipmentSpec, len(candidates))
		for i, g := range candidates {
			input[i] = g.equipment()
		}
		r := rank.Bulk{ScenarioID: e.id, Settings: withGear(e.base, candidates[0], pair), Config: cfg}
		if journal := e.journal; journal != nil {
			variants := make([][][4]int32, len(candidates))
			for i, g := range candidates {
				variants[i] = gearDelta(candidates[0], g)
			}
			journal(map[string]any{"batch_base": candidates[0].equipment(), "batch": variants, "configuration": cfg, "professions": pair, "scenario": e.id})
		}
		rows, err := e.sims.bulk(r, input)
		if err != nil {
			return nil, err
		}
		if e.journal != nil {
			e.journal(map[string]any{"ranked": rows})
		}
		for _, row := range rows {
			g := candidates[row.Index]
			score := row.Metrics.DPS.Mean
			if e.singletons != nil && e.singletons.activeScreens != nil {
				scores := e.singletons.activeScreens
				scores[g] = max(scores[g], score)
			}
			results = append(results, contender{g, score})
		}
	}
	slices.SortStableFunc(results, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	return results[:min(len(results), int(count))], nil
}

func (e *engine) groupLoadouts(gear []loadout) (map[professions][]loadout, []professions) {
	groups := map[professions][]loadout{}
	var order []professions
	seen := map[loadout]bool{}
	for _, g := range gear {
		if seen[g] {
			continue
		}
		seen[g] = true
		if !e.all.legal(g, e.limit) {
			continue
		}
		pair, ok := e.pair(g)
		if !ok {
			continue
		}
		if len(groups[pair]) == 0 {
			order = append(order, pair)
		}
		groups[pair] = append(groups[pair], g)
	}
	return groups, order
}

type measurement struct {
	metrics Metrics
	sets    []string
	pair    professions
}

func (e *engine) measure(g loadout) (measurement, error) {
	if m, ok := e.measured[g]; ok {
		return m, nil
	}
	pair, ok := e.pair(g)
	if !ok {
		return measurement{}, fmt.Errorf("invalid professions for loadout")
	}
	settings := withGear(e.base, g, pair)
	m, err := e.sims.loadout(e.id, settings, e.cfg)
	if err != nil {
		return measurement{}, err
	}
	if m.DPS.Samples == 0 || m.DPS.Mean <= 0 {
		return measurement{}, fmt.Errorf("%s: no positive DPS measurement", e.id)
	}
	mana, sets, err := adapter.GearDetails(settings)
	if err != nil {
		return measurement{}, err
	}
	end, err := adapter.EndMana(e.id, settings, mana)
	if err != nil {
		return measurement{}, err
	}
	if journal := e.journal; journal != nil {
		journal(map[string]any{"final": g.equipment(), "mean": m.DPS, "sample_count": len(m.Iterations), "professions": pair})
	}
	result := measurement{metrics: Metrics{sampleOrigin: m.Origin, scenario: e.id, iterations: m.Iterations, DPS: m.DPS, TPS: m.TPS, ManaLeft: end, ManaSamples: 1, SecondsOOM: m.SecondsOOM, MetPrecision: m.DPS.Error95 <= m.DPS.Mean*e.cfg.TargetErrorPct/100}, sets: sets, pair: pair}
	if e.sampled != nil {
		e.sampled[g] = result.metrics
	}
	e.measured[g] = result
	if e.weaponFinals != nil && g[adapter.MainHand].ID != 0 {
		e.weaponFinals[g] = weaponFinal{measurement: result}
		if e.singletons != nil {
			delete(e.singletons.added, g)
		}
	}
	return result, nil
}

// Finalists keep their simulated proc enchants as a competing option because
// the optimizer selects static enchants by weight.
func (e *engine) optimize(g loadout, only []adapter.ItemSlot) (contender, error) {
	return e.optimizeWithCheck(g, only, nil)
}

func (e *engine) optimizeWithCheck(g loadout, only []adapter.ItemSlot, consider func(loadout, Metrics)) (contender, error) {
	opt, err := e.optimizedGear(g, only)
	if err != nil {
		return contender{}, err
	}
	best, err := e.measure(g)
	if err != nil {
		return contender{}, err
	}
	m, err := e.measure(opt)
	if err != nil {
		return contender{}, err
	}
	if consider != nil {
		consider(g, best.metrics)
		consider(opt, m.metrics)
	}
	if m.metrics.DPS.Mean > best.metrics.DPS.Mean {
		return contender{opt, m.metrics.DPS.Mean}, nil
	}
	return contender{g, best.metrics.DPS.Mean}, nil
}

func (e *engine) appendSlotChoices(choices []loadout, parent loadout, slot adapter.ItemSlot, items []*pool.Item) []loadout {
	choices = append(choices, parent)
	for _, item := range items {
		choices = append(choices, e.swaps(parent, slot, item)...)
	}
	return choices
}

// Rank each parent's weapon combinations before
// comparing the shortlisted full sets together, so one bulk request does not
// contain the entire beam crossed with every weapon, suffix and enchant.
func (e *engine) rankSlot(beam []contender, slot adapter.ItemSlot, items []*pool.Item) ([]contender, error) {
	partition := len(beam) > 1 && (slot == adapter.MainHand || slot == adapter.OffHand)
	var choices, survivors []loadout
	if e.progress != nil {
		e.progress.branch(slot.String(), beam, 1, "slot")
	}
	for i, current := range beam {
		choices = e.appendSlotChoices(choices, current.gear, slot, items)
		if partition {
			if e.progress != nil {
				e.progress.branch(slot.String(), beam[i:i+1], i+1, "parent")
			}
			rows, err := e.rank(choices)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				survivors = append(survivors, row.gear)
			}
			choices = choices[:0]
		}
	}
	if partition {
		if e.progress != nil {
			e.progress.branch(slot.String(), beam, 1, "parent_shortlist")
		}
		return e.rank(survivors)
	}
	return e.rank(choices)
}

// Expand both hands before narrowing either one. Partition by enchanted main
// hand so a bulk request need only hold one set of off-hand variants.
func (e *engine) rankWeapons(beam []contender) ([]contender, error) {
	var finalists []loadout
	for i, parent := range beam {
		if e.progress != nil {
			e.progress.branch(adapter.MainHand.String(), beam[i:i+1], i+1, "weapon_pairs")
		}
		rows, err := e.rankWeaponPairs(parent.gear)
		if err != nil || len(beam) == 1 {
			return rows, err
		}
		for _, row := range rows {
			finalists = append(finalists, row.gear)
		}
	}
	if e.progress != nil {
		e.progress.branch(adapter.MainHand.String(), beam, 1, "weapon_parent_shortlist")
	}
	return e.mergeWeaponFinalists(finalists)
}

func (e *engine) rankWeaponPairs(parent loadout) ([]contender, error) {
	mainHands := []loadout{parent}
	for _, item := range e.selected.BySlot[adapter.MainHand] {
		mainHands = append(mainHands, e.swaps(parent, adapter.MainHand, item)...)
	}
	var shortlist []loadout
	seen := map[piece]bool{}
	for _, g := range mainHands {
		main := g[adapter.MainHand]
		if seen[main] {
			continue
		}
		seen[main] = true
		item := e.all.items[adapter.MainHand][main.ItemKey]
		if item != nil && adapter.IsTwoHanded(item.Gear) {
			shortlist = append(shortlist, g)
			continue
		}
		if e.progress != nil {
			e.progress.Current.Partition = fmt.Sprintf("main_hand/%d/%d/%d", main.ID, main.SuffixID, main.enchant)
		}
		choices := []loadout{g}
		g[adapter.OffHand] = piece{}
		choices = append(choices, g)
		for _, off := range e.selected.BySlot[adapter.OffHand] {
			choices = append(choices, e.swaps(g, adapter.OffHand, off)...)
		}
		rows, err := e.rank(choices)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			shortlist = append(shortlist, row.gear)
		}
	}
	if e.progress != nil {
		e.progress.Current.Partition = "weapon_shortlist"
	}
	return e.rank(shortlist)
}

func (e *engine) singleSlotItems(slot adapter.ItemSlot) []*pool.Item {
	if kept, ok := e.hands[slot]; ok {
		return kept
	}
	// The start can rule out every screened weapon even when another
	// parent can equip one. Rank the pruned items on the current gear.
	return e.selected.BySlot[slot]
}

func (e *engine) fullWeaponChoices(parent loadout) []loadout {
	// When pruning empties a hand, the ordinary search tries only swaps in
	// the remaining hand. With both lists empty, only the parent remains.
	for _, hand := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		if len(e.selected.BySlot[hand]) == 0 {
			other := otherHand(hand)
			return e.appendSlotChoices(nil, parent, other, e.singleSlotItems(other))
		}
	}
	return e.weaponPairs(parent, e.hands[adapter.MainHand], e.hands[adapter.OffHand])
}

// Grow complete loadouts one slot at a time, carrying the configured number
// of finalists so multi-slot combinations can survive intermediate rankings.
func (e *engine) search(start loadout, daggers *daggerPair) ([]contender, error) {
	seed := e.all.seed(start, e.limit)
	beam, err := e.searchBeam(seed, daggers)
	if err != nil {
		return nil, err
	}
	return e.finish(beam, seed)
}

func (e *engine) searchBeam(seed loadout, daggers *daggerPair) ([]contender, error) {
	if e.policy != nil {
		if err := e.prepareScreens(seed); err != nil {
			return nil, err
		}
	}
	beam := []contender{{gear: seed}}
	pairedHands := len(e.selected.BySlot[adapter.MainHand]) > 0 && len(e.selected.BySlot[adapter.OffHand]) > 0
	compareHands := pairedHands || (e.policy != nil && daggers != nil)
	for i := range seed {
		slot := adapter.ItemSlot(i)
		weaponStep := compareHands && slot == adapter.MainHand
		if (len(e.selected.BySlot[slot]) == 0 && !weaponStep) || (compareHands && slot == adapter.OffHand) {
			continue
		}
		var rows []contender
		var err error
		if e.policy != nil && weaponStep {
			var choices []loadout
			width := e.policy.Search.WeaponBeamWidth
			for i, parent := range beam {
				retained := width <= 0 || i < width
				if pairedHands && !retained {
					break
				}
				// With an empty hand list, the ordinary search keeps every
				// parent's incumbent and any remaining single-hand swaps.
				ordinary := e.fullWeaponChoices(parent.gear)
				if retained {
					ordinary = daggers.include(e, parent.gear, ordinary)
				}
				choices = append(choices, ordinary...)
			}
			rows, err = e.rank(choices)
		} else if weaponStep {
			rows, err = e.rankWeapons(beam)
		} else {
			rows, err = e.rankSlot(beam, slot, e.singleSlotItems(slot))
		}
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("%s: no legal candidates at %s", e.id, slot)
		}
		beam = rows
	}
	return beam, nil
}

func (e *engine) finish(beam []contender, seed loadout) ([]contender, error) {
	var finalists []contender
	seen := map[loadout]bool{}
	for _, row := range beam {
		if seen[row.gear] {
			continue
		}
		best, err := e.optimize(row.gear, nil)
		if err != nil {
			return nil, err
		}
		finalists = append(finalists, best)
		seen[row.gear] = true
	}
	if !seen[seed] {
		if _, ok := e.pair(seed); ok {
			incumbent, err := e.measure(seed)
			if err != nil {
				return nil, err
			}
			finalists = append(finalists, contender{seed, incumbent.metrics.DPS.Mean})
		}
	}
	slices.SortStableFunc(finalists, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	return finalists, nil
}

func (e *engine) optimizedGear(g loadout, only []adapter.ItemSlot) (loadout, error) {
	pair, _ := e.pair(g)
	var options []*adapter.SlotEnchants
	for i, p := range g {
		slot := adapter.ItemSlot(i)
		if len(only) > 0 && !slices.Contains(only, slot) {
			continue
		}
		item := e.all.items[i][p.ItemKey]
		if item == nil {
			continue
		}
		var ids []int32
		for _, enchant := range e.all.enchants[slot][p.ID] {
			prof := enchant.GetRequiredProfession()
			if prof == 0 || slices.Contains(pair[:], prof) {
				ids = append(ids, enchant.GetEffectId())
			}
		}
		if len(ids) > 0 {
			options = append(options, &adapter.SlotEnchants{Slot: slot, EffectIds: slices.Compact(ids)})
		}
	}
	gear, err := adapter.OptimizeGear(withGear(e.base, g, pair), e.weights, options)
	return fromProto(gear), err
}
