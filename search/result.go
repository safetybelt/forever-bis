package search

import (
	"fmt"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

type Metrics struct {
	auditRequestID string
	sampleOrigin   adapter.SampleOrigin
	scenario       string
	iterations     []float64
	DPS            adapter.Estimate  `json:"dps"`
	TPS            adapter.Estimate  `json:"tps"`
	TMI            *adapter.Estimate `json:"tmi,omitempty"`
	ChanceOfDeath  *float64          `json:"chance_of_death,omitempty"`
	ManaLeft       float64           `json:"mana_left"`
	ManaSamples    int               `json:"mana_left_samples"`
	SecondsOOM     float64           `json:"seconds_oom"`
	MetPrecision   bool              `json:"met_precision"`
}

// DPS comparisons use percentage points when the baseline is positive and
// raw DPS when the baseline is zero and a percentage is undefined.
type dpsComparison struct {
	gap, margin float64
	absolute    bool
}

func compareDPS(m, base Metrics) dpsComparison {
	if m.scenario != "" && m.scenario == base.scenario && min(len(m.iterations), len(base.iterations)) >= 2 {
		return pairedDifference(m.iterations, base.iterations)
	}
	if base.DPS.Mean == 0 {
		return dpsComparison{m.DPS.Mean - base.DPS.Mean, math.Hypot(m.DPS.Error95, base.DPS.Error95), true}
	}
	ratio := m.DPS.Mean / base.DPS.Mean
	gap, margin := 100*(ratio-1), 100*math.Hypot(m.DPS.Error95, ratio*base.DPS.Error95)/base.DPS.Mean
	return dpsComparison{gap, margin, false}
}

type Change struct {
	DPSDelta         *float64 `json:"dps_delta,omitempty"` // Signed DPS gap when the comparison baseline cannot support a percentage.
	DPSPct           float64  `json:"dps_pct"`
	ErrorPct         float64  `json:"error_pct"`
	Tie              bool     `json:"tie_with_bis"`
	TPSPct           *float64 `json:"tps_pct,omitempty"`
	TMIPct           *float64 `json:"tmi_pct,omitempty"`
	DeathChanceDelta *float64 `json:"chance_of_death_delta,omitempty"`
	ManaLeftPct      *float64 `json:"mana_left_pct,omitempty"`
	SecondsOOMPct    *float64 `json:"seconds_oom_pct,omitempty"`
	ManaLeft         float64  `json:"mana_left_delta"`
	SecondsOOM       float64  `json:"seconds_oom_delta"`
}

func difference(m, base Metrics) Change {
	return formatChange(m, base, compareDPS(m, base))
}

func formatChange(m, base Metrics, d dpsComparison) Change {
	change := Change{ManaLeft: m.ManaLeft - base.ManaLeft, SecondsOOM: m.SecondsOOM - base.SecondsOOM, Tie: math.Abs(d.gap) <= d.margin}
	// The output schema requires numbers even when a percentage is undefined.
	if d.absolute {
		change.DPSDelta = &d.gap
	} else {
		change.DPSPct, change.ErrorPct = d.gap, d.margin
	}
	change.TPSPct = percentChange(m.TPS.Mean, base.TPS.Mean)
	change.ManaLeftPct = percentChange(m.ManaLeft, base.ManaLeft)
	change.SecondsOOMPct = percentChange(m.SecondsOOM, base.SecondsOOM)
	return change
}

// Adaptive precision can stop at different iterations. Compare the ratio of
// means on the shared seed prefix, with its paired delta-method half-width.
func pairedDifference(a, b []float64) dpsComparison {
	n := min(len(a), len(b))
	var sumA, sumB float64
	for i := range n {
		sumA += a[i]
		sumB += b[i]
	}
	if sumB == 0 {
		gain := pairedGain(a, b)
		return dpsComparison{gain.Mean, gain.Error95, true}
	}
	ratio := sumA / sumB
	var squares float64
	for i := range n {
		residual := a[i] - ratio*b[i]
		squares += residual * residual
	}
	errorPct := 196 * math.Sqrt(squares*float64(n)/float64(n-1)) / sumB
	return dpsComparison{100 * (ratio - 1), errorPct, false}
}

func percentChange(value, baseline float64) *float64 {
	if baseline == 0 {
		return nil
	}
	pct := 100 * (value/baseline - 1)
	return &pct
}

type Weapon struct {
	Speed     float64 `json:"speed"`
	MinDamage float64 `json:"min_damage"`
	MaxDamage float64 `json:"max_damage"`
}

type Item struct {
	LongCooldownSeconds int32 `json:"long_cooldown_seconds,omitempty"`
	adapter.ItemAppearance
	Identical         []IdenticalItem      `json:"identical"`
	Stats             map[string]float64   `json:"stats"`
	ArmorType         string               `json:"armor_type,omitempty"`
	WeaponType        string               `json:"weapon_type,omitempty"`
	HandType          string               `json:"hand_type,omitempty"`
	Weapon            *Weapon              `json:"weapon,omitempty"`
	EnchantSpellID    int32                `json:"enchant_spell_id"`
	Slot              string               `json:"slot"`
	ID                int32                `json:"id"`
	SuffixID          int32                `json:"random_suffix_id,omitempty"`
	SuffixName        string               `json:"suffix_name,omitempty"`
	Name              string               `json:"name"`
	Ilvl              int32                `json:"ilvl"`
	Enchant           int32                `json:"enchant"`
	EnchantName       string               `json:"enchant_name,omitempty"`
	Sources           []adapter.ItemSource `json:"sources"`
	Restrictions      []pool.Restriction   `json:"restrictions"`
	NewItem           bool                 `json:"new_item"`
	UnsimulatedEffect bool                 `json:"unsimulated_effect"`
}

func (c *catalog) entry(slot adapter.ItemSlot, p piece) Item {
	i := c.items[slot][p.ItemKey]
	ilvl := i.Gear.GetIlvl()
	if scaling := i.Gear.GetScalingOptions()[0]; scaling != nil {
		ilvl = scaling.GetIlvl()
	}
	var enchant *adapter.Enchant
	for _, option := range c.enchants[slot][p.ID] {
		if option.GetEffectId() == p.enchant {
			enchant = option
			break
		}
	}
	item := Item{ItemAppearance: adapter.Appearance(i.Gear), Identical: []IdenticalItem{},
		Slot: slot.String(), ID: p.ID, SuffixID: p.SuffixID, SuffixName: i.SuffixName,
		Name: i.DisplayName, Ilvl: ilvl, Stats: i.Stats.NamedStats(),
		Enchant: p.enchant, EnchantName: enchant.GetName(), EnchantSpellID: enchant.GetSpellId(),
		Sources: i.Sources, Restrictions: i.Restrictions, NewItem: i.NewItem, UnsimulatedEffect: i.UnsimulatedEffect,
	}
	if spells := enchant.GetApplySpellIds(); len(spells) > 0 {
		item.EnchantSpellID = spells[0]
	}
	if v := i.Gear.GetArmorType(); v != 0 {
		item.ArmorType = v.String()
	}
	if v := i.Gear.GetWeaponType(); v != 0 {
		item.WeaponType = v.String()
	} else if v := i.Gear.GetRangedWeaponType(); v != 0 {
		item.WeaponType = v.String()
	}
	if v := i.Gear.GetHandType(); v != 0 {
		item.HandType = v.String()
	}
	if speed := i.Gear.GetWeaponSpeed(); speed > 0 {
		item.Weapon = &Weapon{speed, i.Stats.WeaponDamageMin, i.Stats.WeaponDamageMax}
	}
	return item
}

// TankConstraints records eligibility evidence for a tank setup. Nested evidence identifies
// the measured setup by the SHA-256 of its final wowsims_link.
type TankConstraints struct {
	SetupSHA256  string   `json:"setup_sha256,omitempty"`
	TPSShortfall *float64 `json:"tps_shortfall,omitempty"`
	TMIExcess    *float64 `json:"tmi_excess,omitempty"`
	CritImmune   bool     `json:"crit_immune"`
	TMIMax       *float64 `json:"tmi_max,omitempty"`
	TMIMarginPct *float64 `json:"tmi_margin_pct,omitempty"`
	TPSMin       *float64 `json:"tps_min,omitempty"`
	TPSRule      string   `json:"tps_rule,omitempty"`
}

type Set struct {
	WowsimsLink string           `json:"wowsims_link"`
	Gear        []Item           `json:"gear"`
	Professions []string         `json:"professions"`
	Metrics     Metrics          `json:"metrics"`
	Bonuses     []string         `json:"set_bonuses"`
	Constraints *TankConstraints `json:"constraints,omitempty"`
}

// VerifiedSimLinkID reconstructs the measured setup from the configured build and published set.
func (s Set) VerifiedSimLinkID(directory string, build config.TalentBuild, race string) ([32]byte, error) {
	gear, err := loadoutFromSet(s)
	if err != nil {
		return [32]byte{}, err
	}
	resolved, ok := adapter.ParseRace(race)
	if !ok || resolved == 0 {
		return [32]byte{}, fmt.Errorf("unknown race %q", race)
	}
	var pair professions
	if len(s.Professions) > len(pair) {
		return [32]byte{}, fmt.Errorf("too many professions")
	}
	for i, name := range s.Professions {
		profession, ok := adapter.ParseProfession(name)
		if !ok || profession == 0 {
			return [32]byte{}, fmt.Errorf("unknown profession %q", name)
		}
		pair[i] = profession
	}
	settings := withGear(build.Settings, gear, pair)
	settings.Player.Race = resolved
	return adapter.VerifiedSimLinkID(directory, settings, s.WowsimsLink)
}

func (e *engine) set(g loadout) (Set, error) {
	m := e.measured[g]
	link, err := adapter.SimLink(e.directory, withGear(e.base, g, m.pair))
	if err != nil {
		return Set{}, err
	}
	s := Set{WowsimsLink: link, Metrics: m.metrics, Bonuses: m.sets}
	for _, prof := range m.pair {
		if prof != 0 {
			s.Professions = append(s.Professions, prof.String())
		}
	}
	for i, p := range g {
		if p.ID != 0 {
			s.Gear = append(s.Gear, e.all.entry(adapter.ItemSlot(i), p))
		}
	}
	return s, nil
}

type Alternative struct {
	belowFloor      bool
	WowsimsLink     string   `json:"wowsims_link,omitempty"`
	EmptyPartner    bool     `json:"empty_partner,omitempty"`
	BetterThanBiS   bool     `json:"better_than_bis,omitempty"`
	PairedWith      *Item    `json:"paired_with,omitempty"`
	ReplacesOffHand bool     `json:"replaces_off_hand,omitempty"`
	Item            Item     `json:"item"`
	Metrics         Metrics  `json:"metrics"`
	Change          Change   `json:"change"`
	Lost            []string `json:"set_bonuses_lost,omitempty"`
}

type RestrictedOption struct {
	Slot        string           `json:"slot"`
	Restriction pool.Restriction `json:"restriction"`
	Best        *Alternative     `json:"best_without"`
}

func (a Alternative) restrictions() []pool.Restriction {
	if a.PairedWith != nil {
		return slices.Concat(a.Item.Restrictions, a.PairedWith.Restrictions)
	}
	return a.Item.Restrictions
}

func usableWithout(restrictions []pool.Restriction, r pool.Restriction) bool {
	for _, other := range restrictions {
		switch r.Kind {
		case pool.FactionRestriction, pool.FactionSourceRestriction:
			if other.Faction != "" && r.Faction == other.Faction {
				return false
			}
		case pool.ProfessionRestriction:
			if other.Profession == r.Profession {
				return false
			}
		}
	}
	return true
}

type WithoutBonus struct {
	Bonus  string `json:"bonus"`
	Best   Set    `json:"best"`
	Change Change `json:"change"`
}

// BuildComparison is present only for builds whose gear lives on a separate page.
type BuildComparison struct {
	AlternativesPolicy       int                        `json:"alternatives_policy,omitempty"`
	WeaponPartners           *WeaponPartners            `json:"weapon_partners,omitempty"`
	Alternatives             map[string][]Alternative   `json:"alternatives"`
	LongCooldownAlternatives map[string][]Alternative   `json:"long_cooldown_alternatives,omitempty"`
	AlternativeSlots         map[string]AlternativeSlot `json:"alternative_slots"`
	Restricted               []RestrictedOption         `json:"restricted_alternatives,omitempty"`
	Ties                     []Set                      `json:"ties,omitempty"`
	Races                    []RaceResult               `json:"race_comparison"`
}

type StatWeight struct {
	Weight float64 `json:"weight"`
	Error  float64 `json:"error"`
}
type StatWeights map[string]map[string]StatWeight

func buildStatWeights(w adapter.MetricWeights, role config.Role) StatWeights {
	metric := func(values, errors adapter.GearWeights) map[string]StatWeight {
		out := make(map[string]StatWeight)
		for _, stat := range w.StatsToWeigh {
			out[stat.String()] = StatWeight{values.Stats[stat], errors.Stats[stat]}
		}
		for _, stat := range w.WeightedPseudoStats() {
			out[stat.String()] = StatWeight{values.PseudoStats[stat], errors.PseudoStats[stat]}
		}
		return out
	}
	if role == config.Tank {
		return StatWeights{"tps": metric(w.TPS, w.TPSStdev), "tmi": metric(w.TMI, w.TMIStdev)}
	}
	return StatWeights{"dps": metric(w.DPS, w.DPSStdev)}
}

type BuildResult struct {
	StatWeights StatWeights `json:"stat_weights,omitempty"`
	*BuildComparison
	config.BuildDetails
	Without  []WithoutBonus `json:"without_bonus,omitempty"`
	Screened bool           `json:"screened"`
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Purpose  string         `json:"purpose"`
	Best     Set            `json:"best"`
	Change   Change         `json:"change"`
}

type RaceResult struct {
	ChangeFromBiS *Change `json:"change_from_bis,omitempty"`
	Race          string  `json:"race"`
	Gear          Set     `json:"set"`
	Change        Change  `json:"change"`
	Unavailable   []Item  `json:"unavailable_items"`
}

// ImprovesDPS reports whether this race beat the searched race by more than
// the comparison margin. Paired samples can have different full-run means.
func (r RaceResult) ImprovesDPS(searchedMean float64) bool {
	c := r.Change
	if c.DPSDelta != nil {
		return !c.Tie && *c.DPSDelta > 0
	}
	// Older lists omitted the signed gap for absolute comparisons.
	if searchedMean == 0 || (c.DPSPct == 0 && c.ErrorPct == 0) {
		return !c.Tie && r.Gear.Metrics.DPS.Mean > searchedMean
	}
	return c.DPSPct > c.ErrorPct
}

type AlternativeSlot struct {
	Candidates int     `json:"candidates"`
	FloorPct   float64 `json:"floor_pct"`
}

type BuildSearch struct {
	AlternativesPolicy       int             `json:"alternatives_policy,omitempty"`
	WeaponPartners           *WeaponPartners `json:"weapon_partners,omitempty"`
	StatWeights              StatWeights     `json:"stat_weights,omitempty"`
	checks                   []Check
	LongCooldownAlternatives map[string][]Alternative   `json:"long_cooldown_alternatives,omitempty"`
	AlternativeSlots         map[string]AlternativeSlot `json:"alternative_slots"`
	Screened                 bool                       `json:"screened"`
	Build                    string                     `json:"build"`
	Race                     string                     `json:"race"`
	Best                     Set                        `json:"best"`
	Ties                     []Set                      `json:"ties,omitempty"`
	Alternatives             map[string][]Alternative   `json:"alternatives"`
	Restricted               []RestrictedOption         `json:"restricted_alternatives,omitempty"`
	Without                  []WithoutBonus             `json:"without_bonus,omitempty"`
}

// Challenger keeps the race-specific gear comparison and set-bonus targets.
type Challenger struct {
	// Only version 1 published separate challenger alternatives.
	Alternatives map[string][]Alternative `json:"alternatives,omitempty"`
	checks       []Check
	Build        string         `json:"build"`
	Race         string         `json:"race"`
	Best         Set            `json:"best"`
	Ties         []Set          `json:"ties,omitempty"`
	Without      []WithoutBonus `json:"without_bonus,omitempty"`
}

func (b BuildSearch) challenger() *Challenger {
	return &Challenger{checks: b.checks, Build: b.Build, Race: b.Race, Best: b.Best, Ties: b.Ties, Without: b.Without}
}

type Result struct {
	Fight      *FightView        `json:"fight,omitempty"`
	FixedTiers []FixedTier       `json:"fixed_tiers,omitempty"`
	PageNotes  []config.PageNote `json:"page_notes"`
	config.BuildDetails
	Spec string `json:"spec"`
	BuildSearch
	Builds    []BuildResult `json:"talent_comparison"`
	Races     []RaceResult  `json:"race_comparison"`
	OtherRace *Challenger   `json:"other_race_bis,omitempty"`
}

func lost(before, after []string) []string {
	var result []string
	for _, bonus := range before {
		if !slices.Contains(after, bonus) {
			result = append(result, bonus)
		}
	}
	return result
}
