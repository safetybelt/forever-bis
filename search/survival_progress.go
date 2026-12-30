package search

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"
)

type survivalParent struct {
	Ordinal int    `json:"ordinal"`
	Digest  string `json:"gear_digest"`
}

type survivalPosition struct {
	Phase       string           `json:"phase"`
	Pass        int              `json:"pruning_pass"`
	Slot        string           `json:"slot,omitempty"`
	Parents     []survivalParent `json:"parents,omitempty"`
	Partition   string           `json:"partition,omitempty"`
	Professions []string         `json:"professions,omitempty"`
	Ranking     string           `json:"ranking,omitempty"`
	Cohort      string           `json:"cohort_digest,omitempty"`
	Active      string           `json:"active_digest,omitempty"`
	Sequence    int              `json:"sequence"`
	Budget      int32            `json:"iteration_budget,omitempty"`
	Completed   int              `json:"completed"`
	Planned     int              `json:"round_local_planned,omitempty"`
}

// Only two snapshots cross a segment boundary. During replay the saved
// frontier belongs to the exact cohort and traversal occurrence that wrote it.
type survivalProgress struct {
	Build               string           `json:"build"`
	Current             survivalPosition `json:"current"`
	Furthest            survivalPosition `json:"furthest"`
	Winner              string           `json:"first_winner_at,omitempty"`
	AwaitingFirstWinner bool             `json:"awaiting_first_winner,omitempty"`
	replaying           bool
}

func restoreSurvivalProgress(dir, build string) (*survivalProgress, error) {
	p := &survivalProgress{Build: build}
	var marker struct {
		Progress *survivalProgress `json:"survival_progress"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "resumed-from.json"))
	if err == nil {
		if err := json.Unmarshal(data, &marker); err != nil {
			return nil, err
		}
		if prior := marker.Progress; prior != nil {
			if prior.Build != build {
				return nil, fmt.Errorf("survival progress belongs to %q", prior.Build)
			}
			p.Furthest, p.Winner, p.replaying = prior.Furthest, prior.Winner, true
			p.AwaitingFirstWinner = prior.AwaitingFirstWinner
		}
	} else if errors.Is(err, os.ErrNotExist) {
		// Only a fresh build can establish that selection has never happened.
		p.AwaitingFirstWinner = true
	} else {
		return nil, err
	}
	p.phase("pruning", 1)
	return p, nil
}

func (p *survivalProgress) phase(name string, pass int) {
	p.Current = survivalPosition{Phase: name, Pass: pass, Sequence: p.Current.Sequence + 1}
	p.confirm()
}

func (p *survivalProgress) confirm() {
	if p.replaying {
		c, f := p.Current, p.Furthest
		if c.Sequence != f.Sequence || c.Completed < f.Completed {
			return
		}
		c.Completed = f.Completed
		if !reflect.DeepEqual(c, f) {
			return
		}
		p.replaying = false
	}
	p.Furthest = p.Current
}

func gearDigest(gear iter.Seq[loadout]) string {
	h := sha256.New()
	for g := range gear {
		var buf [len(g) * 12]byte
		for i, p := range g {
			binary.LittleEndian.PutUint32(buf[i*12:], uint32(p.ID))
			binary.LittleEndian.PutUint32(buf[i*12+4:], uint32(p.SuffixID))
			binary.LittleEndian.PutUint32(buf[i*12+8:], uint32(p.enchant))
		}
		h.Write(buf[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (p *survivalProgress) branch(slot string, beam []contender, first int, partition string) {
	parents := make([]survivalParent, len(beam))
	for i, row := range beam {
		parents[i] = survivalParent{first + i, gearDigest(slices.Values([]loadout{row.gear}))}
	}
	p.Current = survivalPosition{Phase: "beam", Pass: p.Current.Pass, Sequence: p.Current.Sequence + 1}
	p.Current.Slot, p.Current.Parents, p.Current.Partition = slot, parents, partition
	p.confirm()
}

func (p *survivalProgress) group(gear []loadout, pair professions, qualifying bool) {
	p.Current.Sequence++
	p.Current.Professions = []string{pair[0].String(), pair[1].String()}
	p.Current.Cohort = gearDigest(slices.Values(gear))
	p.Current.Active = ""
	p.Current.Ranking = "provisional"
	if qualifying {
		p.Current.Ranking = "qualifying"
	}
	p.Current.Budget, p.Current.Completed, p.Current.Planned = 0, 0, 0
	p.confirm()
}

func (p *survivalProgress) round(budget int32, planned int, active iter.Seq[loadout]) func(int) {
	p.Current.Sequence++
	p.Current.Active = gearDigest(active)
	p.Current.Budget, p.Current.Completed, p.Current.Planned = budget, 0, planned
	p.confirm()
	return func(completed int) {
		p.Current.Completed = completed
		p.confirm()
	}
}

func (p *survivalProgress) winner(now time.Time) {
	if p.AwaitingFirstWinner {
		p.Winner = now.UTC().Format(time.RFC3339Nano)
		p.AwaitingFirstWinner = false
	}
	p.phase("first_winner_selected", p.Current.Pass)
}
