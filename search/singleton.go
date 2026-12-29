package search

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

var singletonSources = [...]adapter.SourceCategory{
	adapter.SourceDungeon, adapter.SourceCrafted, adapter.SourceQuest, adapter.SourceVendor,
	adapter.SourceReputation, adapter.SourceWorldDrop, adapter.SourcePvP,
}

type singletonSelection struct {
	source adapter.SourceCategory
	side   adapter.Faction
}

func (s singletonSelection) key() string { return string(s.source) + "/" + string(s.side) }
func singletonSelections() iter.Seq[singletonSelection] {
	return func(yield func(singletonSelection) bool) {
		for _, source := range singletonSources {
			for _, side := range []adapter.Faction{adapter.Alliance, adapter.Horde} {
				if !yield(singletonSelection{source, side}) {
					return
				}
			}
		}
	}
}
func (s singletonSelection) accepts(it *pool.Item) bool {
	return it != nil && !slices.ContainsFunc(it.Restrictions, func(r pool.Restriction) bool { return r.Faction != "" && r.Faction != s.side }) &&
		slices.ContainsFunc(it.Sources, func(r adapter.ItemSource) bool { return r.Category == s.source && (r.Side == "" || r.Side == s.side) })
}

type singletonCoverage struct {
	// Reservations belong to a logical target and survive segment replay.
	Logical         string                      `json:"logical_run"`
	Build           string                      `json:"build"`
	Pin             string                      `json:"pin"`
	Reservations    map[string]*pairReservation `json:"reservations"`
	Selections      map[string]*pairDisposition `json:"selections"`
	Reference       string                      `json:"final_reference"`
	ReceiptWriter   string                      `json:"receipt_writer,omitempty"`
	ReceiptSequence int                         `json:"receipt_sequence,omitempty"`
	pendingReceipt  bool
	path            string
	screens         map[adapter.ItemSlot]map[loadout]float64
	activeScreens   map[loadout]float64
	hands           map[adapter.ItemSlot][]*pool.Item
	samples         map[string]adapter.DPSMeasurement
	requests        map[string][]byte
	added           map[loadout]bool
	replay          bool
}
type pairReservation struct {
	Request   string                 `json:"request"`
	Gear      *adapter.EquipmentSpec `json:"gear"`
	Reference string                 `json:"reference"`
	Status    string                 `json:"status"`
	Reason    string                 `json:"reason,omitempty"`
}
type pairDisposition struct {
	BeforeEvidence  string `json:"before_evidence,omitempty"`
	BeforeReference string `json:"before_reference"`
	Before          string `json:"before"`
	After           string `json:"after"`
	Evidence        string `json:"evidence,omitempty"`
	Change          string `json:"change,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Reused          string `json:"reused_request,omitempty"`
}

func (e *engine) newSingletons() *singletonCoverage {
	return &singletonCoverage{
		Build: e.id, Logical: os.Getenv("LOGICAL"), Pin: e.upstreamPin,
		Reservations: map[string]*pairReservation{}, Selections: map[string]*pairDisposition{},
		screens: map[adapter.ItemSlot]map[loadout]float64{adapter.MainHand: {}, adapter.OffHand: {}},
		samples: map[string]adapter.DPSMeasurement{}, requests: map[string][]byte{}, added: map[loadout]bool{},
	}
}
func (e *engine) startSingletons() error {
	state := e.newSingletons()
	if path := os.Getenv("SINGLETON_CHECKPOINT"); path != "" && state.Logical != "" {
		state.path = path
		snapshot := state.checkpoint()
		if err := readTarget(filepath.Dir(path), filepath.Base(path), &snapshot); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		state.samples, state.requests = snapshot.Samples, snapshot.Requests
		if state.Build != e.id || state.Logical != os.Getenv("LOGICAL") || state.Pin != e.upstreamPin {
			return fmt.Errorf("singleton checkpoint identity mismatch for %s", e.id)
		}
	}
	e.singletons = state
	return nil
}

type singletonCheckpoint struct {
	*singletonCoverage
	Requests map[string][]byte                 `json:"exact_requests"`
	Samples  map[string]adapter.DPSMeasurement `json:"sample_blocks"`
}

func (s *singletonCoverage) checkpoint() singletonCheckpoint {
	return singletonCheckpoint{s, s.requests, s.samples}
}
func (s *singletonCoverage) save() error {
	path := s.path
	if path == "" {
		return nil
	}
	data, err := json.Marshal(s.checkpoint())
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".singleton-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// A receipt is acknowledged outside the runner before the corresponding state
// transition permits a dispatch. Recovery overlays it on older checkpoints.
func (s *singletonCoverage) receipt() error {
	client := os.Getenv("SINGLETON_RECEIPTS")
	if s.replay || client == "" || s.path == "" {
		return s.save()
	}
	// The exact local write-ahead record spends the slot. Until its immutable
	// receipt is acknowledged, retry only these same bytes and sequence.
	s.ReceiptWriter = os.Getenv("SINGLETON_WRITER_ID")
	s.ReceiptSequence++
	s.pendingReceipt = true
	return s.acknowledge()
}

func (s *singletonCoverage) acknowledge() error {
	if err := s.save(); err != nil {
		return err
	}
	client := os.Getenv("SINGLETON_RECEIPTS")
	node := os.Getenv("SINGLETON_RECEIPT_NODE")
	if node == "" {
		node = "node"
	}
	cmd := exec.Command(node, client, "save", s.path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("persist singleton receipt %d: %w", s.ReceiptSequence, err)
	}
	s.pendingReceipt = false
	return nil
}

func nonHand(g loadout) loadout {
	g[adapter.MainHand], g[adapter.OffHand] = piece{}, piece{}
	return g
}

// Hand evidence is an ordering hint only. Keep the strongest ordinary score
// for each exact effect within each evidence tier.
type effectScore struct {
	tier   int
	mean   float64
	effect int32
}

func compareEffect(a, b effectScore) int {
	return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.mean, a.mean), cmp.Compare(a.effect, b.effect))
}

type singletonHand struct {
	item    *pool.Item
	best    effectScore
	prune   float64
	effects []int32
}

func (e *engine) singletonHands(w loadout, slot adapter.ItemSlot) []singletonHand {
	evidence := map[pool.ItemKey]map[int32]effectScore{}
	remember := func(g loadout, tier int, score float64) {
		if nonHand(g) != nonHand(w) || g[slot].ID == 0 {
			return
		}
		p := g[slot]
		effects := evidence[p.ItemKey]
		if effects == nil {
			effects = map[int32]effectScore{}
			evidence[p.ItemKey] = effects
		}
		v := effectScore{tier, score, p.enchant}
		if old, ok := effects[p.enchant]; !ok || compareEffect(v, old) < 0 {
			effects[p.enchant] = v
		}
	}
	for g, score := range e.singletons.screens[slot] {
		remember(g, 1, score)
	}
	for g, m := range e.weaponFinals {
		if !e.singletons.added[g] && m.metrics.scenario == e.id && m.metrics.auditSample().valid(e.cfg) {
			remember(g, 0, m.metrics.DPS.Mean)
		}
	}
	items, ok := e.admitted[slot]
	if !ok {
		items, _ = e.admitAlternatives(w, slot)
	}
	e.singletons.hands[slot] = items
	var out []singletonHand
	seen := map[pool.ItemKey]bool{}
	for _, it := range items {
		if seen[it.Key()] || adapter.IsTwoHanded(it.Gear) {
			continue
		}
		seen[it.Key()] = true
		h := singletonHand{item: it, best: effectScore{tier: 2}, prune: e.weights.Score(slot, it.Gear, it.Stats)}
		effects := slices.SortedFunc(maps.Values(evidence[it.Key()]), compareEffect)
		if len(effects) > 0 {
			h.best = effects[0]
		}
		for _, v := range effects {
			h.effects = append(h.effects, v.effect)
		}
		incumbent := w[slot].enchant
		if incumbent != 0 && slices.ContainsFunc(e.all.enchants[slot][it.Key().ID], func(en *adapter.Enchant) bool { return en.GetEffectId() == incumbent }) && !slices.Contains(h.effects, incumbent) {
			h.effects = append(h.effects, incumbent)
		}
		if !slices.Contains(h.effects, 0) {
			h.effects = append(h.effects, 0)
		}
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b singletonHand) int {
		return cmp.Or(
			cmp.Compare(a.best.tier, b.best.tier), cmp.Compare(b.best.mean, a.best.mean),
			cmp.Compare(b.prune, a.prune), cmp.Compare(a.item.Key().ID, b.item.Key().ID),
			cmp.Compare(a.item.SuffixID, b.item.SuffixID),
		)
	})
	return out
}
func (s singletonSelection) shortlist(hands []singletonHand) []singletonHand {
	var out []singletonHand
	for _, h := range hands {
		if s.accepts(h.item) {
			out = append(out, h)
			if len(out) == 3 {
				break
			}
		}
	}
	return out
}
func diagonals(n, m int) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		for sum := 0; sum < n+m-1; sum++ {
			for i := max(0, sum-m+1); i < min(sum+1, n); i++ {
				if !yield(i, sum-i) {
					return
				}
			}
		}
	}
}
func (e *engine) singletonCandidate(w loadout, mh, oh []singletonHand) (loadout, string) {
	if len(mh) == 0 || len(oh) == 0 {
		return loadout{}, "empty hand shortlist"
	}
	for i, j := range diagonals(len(mh), len(oh)) {
		m, o := mh[i], oh[j]
		for a, b := range diagonals(len(m.effects), len(o.effects)) {
			g := w
			g[adapter.MainHand] = piece{m.item.Key(), m.effects[a]}
			g[adapter.OffHand] = piece{o.item.Key(), o.effects[b]}
			if e.unavailable(g) == "" {
				return g, ""
			}
		}
	}
	return loadout{}, "no legal complete setup"
}

type singletonWitness struct {
	style string
	gear  loadout
	score float64
}

func (e *engine) singletonWitnesses(w loadout) map[string]singletonWitness {
	found := map[string]singletonWitness{}
	ref := e.weaponFinals[w]
	if !ref.metrics.auditSample().valid(e.cfg) {
		return found
	}
	for g, m := range e.weaponFinals {
		e.addSingletonWitness(found, w, g, m, ref)
	}
	return found
}
func (e *engine) addSingletonWitness(found map[string]singletonWitness, w, g loadout, m, ref weaponFinal) {
	if !ref.metrics.auditSample().valid(e.cfg) {
		return
	}
	if nonHand(g) != nonHand(w) || !m.metrics.auditSample().valid(e.cfg) {
		return
	}
	mh, oh := e.all.items[adapter.MainHand][g[adapter.MainHand].ItemKey], e.all.items[adapter.OffHand][g[adapter.OffHand].ItemKey]
	if mh == nil || (oh == nil && !e.twoHand(g)) {
		return
	}
	if g != w && !e.rankedWeapons[g] && (!e.singletonKept(adapter.MainHand, mh) || oh != nil && !e.singletonKept(adapter.OffHand, oh)) {
		return
	}
	if !e.all.legal(g, e.limit) {
		return
	}
	c, ok := e.weaponComparison(m, ref, g == w)
	if !ok || !nonnegative(c.CandidateMean) || !nonnegative(c.ReferenceMean) || !nonnegative(c.Error95) {
		return
	}
	style := "measured pair"
	if oh == nil {
		style = "two-hander only"
	}
	for s := range singletonSelections() {
		if !s.accepts(mh) || oh != nil && !s.accepts(oh) {
			continue
		}
		old := found[s.key()]
		if old.style == "measured pair" && style != old.style {
			continue
		}
		if old.style == style && (old.score > c.CandidateMean || old.score == c.CandidateMean && compareHands(old.gear, g) <= 0) {
			continue
		}
		found[s.key()] = singletonWitness{style, g, c.CandidateMean}
	}
}
func compareHands(a, b loadout) int {
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		x, y := a[slot], b[slot]
		if n := cmp.Or(cmp.Compare(x.ID, y.ID), cmp.Compare(x.SuffixID, y.SuffixID), cmp.Compare(x.enchant, y.enchant)); n != 0 {
			return n
		}
	}
	return 0
}
func (e *engine) singletonKept(slot adapter.ItemSlot, it *pool.Item) bool {
	has := func(row *pool.Item) bool { return row.Key() == it.Key() }
	return slices.ContainsFunc(e.singletons.hands[slot], has) || slices.ContainsFunc(e.selected.BySlot[slot], has)
}
func (e *engine) coverSingletons(w loadout, p *promotionCheck) error {
	state := e.singletons
	if state == nil {
		return nil
	}
	if e.admitted == nil {
		e.admitted = map[adapter.ItemSlot][]*pool.Item{}
	}
	if state.pendingReceipt {
		if err := state.acknowledge(); err != nil {
			return err
		}
	}
	state.hands = map[adapter.ItemSlot][]*pool.Item{}
	mh, oh := e.singletonHands(w, adapter.MainHand), e.singletonHands(w, adapter.OffHand)
	witnesses := e.singletonWitnesses(w)
	ref, err := e.auditRequest(w)
	if err != nil {
		return err
	}
	state.Reference = ref
	for s := range singletonSelections() {
		key := s.key()
		if state.Selections[key] == nil {
			style := witnesses[key].style
			if style == "" {
				style = "neither"
			}
			d := &pairDisposition{Before: style, BeforeReference: ref}
			if v := witnesses[key]; v.style != "" {
				d.BeforeEvidence, err = e.auditRequest(v.gear)
				if err != nil {
					return err
				}
			}
			state.Selections[key] = d
		}
		state.Selections[key].Reason = "awaiting final comparison"
		state.Selections[key].Reused = ""
	}
	// Publish the new reference and all of its revalidated dispositions together.
	if err := e.recordSingletonCoverage(witnesses); err != nil {
		return err
	}
	for s := range singletonSelections() {
		key := s.key()
		d := state.Selections[key]
		d.Reason = ""
		if witnesses[key].style == "measured pair" {
			continue
		}
		g, reason := e.singletonCandidate(w, s.shortlist(mh), s.shortlist(oh))
		if reason != "" {
			d.Reason = reason
			continue
		}
		if err := e.trySingleton(w, g, key, witnesses, p); err != nil {
			return err
		}
	}
	return e.recordSingletonCoverage(witnesses)
}

func (e *engine) trySingleton(w, g loadout, key string, witnesses map[string]singletonWitness, p *promotionCheck) error {
	state := e.singletons
	d := state.Selections[key]
	request, err := e.auditRequest(g)
	if err != nil {
		return err
	}
	r := state.Reservations[key]
	for _, prior := range state.Reservations {
		if prior.Request == request {
			r = prior
			break
		}
	}
	if r != nil && r.Request == request && r.Status == "failed" {
		d.Reason = r.Reason
		if state.Reservations[key] != r {
			d.Reused = request
		}
		return nil
	}
	if _, exact := e.weaponFinals[g]; exact {
		d.Reason = "missing valid final comparison"
		return nil
	}
	var saveErr error
	reserve := func() error {
		if r != nil && r.Request == request {
			return nil
		}
		if r != nil {
			d.Reason = "selection reservation spent"
			return errors.New(d.Reason)
		}
		if os.Getenv("SINGLETON_ALLOWANCE") == "unverified" && !state.replay {
			d.Reason = "remaining reservation allowance unverified"
			return errors.New(d.Reason)
		}
		if len(state.Reservations) >= 2*len(singletonSources) {
			d.Reason = "build reservation limit reached"
			return errors.New(d.Reason)
		}
		pair, _ := e.pair(g)
		exact := adapter.FinalRequest(e.id, withGear(e.base, g, pair), adapter.RankDPS, e.cfg.MaxIterations, e.cfg.TargetErrorPct, true)
		data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(exact)
		if err != nil {
			saveErr = err
			return err
		}
		state.requests[request] = data
		r = &pairReservation{Request: request, Reference: state.Reference, Gear: g.equipment(), Status: "reserved"}
		state.Reservations[key] = r
		saveErr = state.receipt()
		return saveErr
	}
	dispatch := func() error {
		if r.Status == "measured" {
			d.Reason = "measured request sample unavailable"
			return errors.New(d.Reason)
		}
		if r.Status == "dispatch_unknown" {
			d.Reason = "dispatch outcome unknown"
			return errors.New(d.Reason)
		}
		if os.Getenv("SINGLETON_RECEIPTS") == "" || state.path == "" || state.replay {
			return nil
		}
		r.Status = "dispatch_unknown"
		saveErr = state.receipt()
		return saveErr
	}
	m, err := e.measureSingleton(g, request, reserve, dispatch)
	if saveErr != nil {
		return saveErr
	}
	if err != nil {
		if d.Reason != "" {
			return nil
		}
		if state.replay {
			return err
		}
		d.Reason = err.Error()
		if r != nil && r.Request == request {
			r.Status = "failed"
			r.Reason = d.Reason
		}
		if err := state.save(); err != nil {
			return err
		}
		return nil
	}
	if r != nil && r.Request == request {
		r.Status = "measured"
	} else {
		d.Reused = request
	}
	e.addSingletonWitness(witnesses, w, g, e.weaponFinals[g], e.weaponFinals[w])
	if witnesses[key].style == "measured pair" {
		p.consider(adapter.MainHand, g, m)
	}
	if witnesses[key].style != "measured pair" {
		d.Reason = "missing valid final comparison"
	}
	if err := state.save(); err != nil {
		return err
	}
	return nil
}

func (e *engine) recordSingletonCoverage(witnesses map[string]singletonWitness) error {
	state := e.singletons
	for s := range singletonSelections() {
		key := s.key()
		d := state.Selections[key]
		v := witnesses[key]
		d.After = v.style
		d.Change = ""
		d.Evidence = ""
		if v.style == "" {
			d.After = "neither"
			continue
		}
		evidence, err := e.auditRequest(v.gear)
		d.Evidence = evidence
		if err != nil {
			return err
		}
		if v.style != "measured pair" {
			continue
		}
		d.Reason = ""
		if _, added := state.samples[d.Evidence]; added {
			if r := state.Reservations[key]; r == nil || r.Request != d.Evidence {
				d.Reused = d.Evidence
			}
		}
		switch d.Before {
		case "neither":
			d.Change = "first complete setup"
		case "two-hander only":
			d.Change = "additional weapon style"
		}
	}
	if e.journal != nil {
		e.journal(map[string]any{"singleton_coverage": state})
	}
	return state.save()
}

// Ordinary final requests carry the ordered hands, applied imbues, professions,
// settings, seed and precision. Their sampled prefix is the target cache block.
func (e *engine) measureSingleton(g loadout, request string, reserve, dispatch func() error) (Metrics, error) {
	pair, _ := e.pair(g)
	row, restored := e.singletons.samples[request]
	if !restored {
		if _, live := e.sims.(liveSimulations); live && adapter.HasSimulationCache() {
			defer adapter.BeforeRaidMiss(reserve)()
			defer adapter.BeforeRaidDispatch(dispatch)()
		} else if err := reserve(); err != nil {
			return Metrics{}, err
		} else if err := dispatch(); err != nil {
			return Metrics{}, err
		}
		defer adapter.StageScope("singleton pair " + request)()
		var err error
		row, err = e.sims.loadout(e.id, withGear(e.base, g, pair), e.cfg)
		if err != nil {
			return Metrics{}, err
		}
		e.singletons.samples[request] = row
	}
	e.singletons.added[g] = true

	m := Metrics{scenario: e.id, iterations: row.Iterations, sampleOrigin: row.Origin, DPS: row.DPS, TPS: row.TPS, SecondsOOM: row.SecondsOOM, MetPrecision: row.DPS.Error95 <= row.DPS.Mean*e.cfg.TargetErrorPct/100}
	if !m.auditSample().valid(e.cfg) || m.DPS.Mean <= 0 || !nonnegative(m.DPS.Mean) || !nonnegative(m.DPS.Error95) {
		return Metrics{}, errors.New("incomplete final sample block")
	}
	e.weaponFinals[g] = weaponFinal{measurement: measurement{pair: pair, metrics: m}}
	return m, nil
}
