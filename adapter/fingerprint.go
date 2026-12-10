package adapter

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// SimIdentity separates shared/class simulation code from individual gear records.
type SimIdentity struct {
	Fingerprint string
	records     map[recordID][][sha256.Size]byte
}
type recordID struct {
	kind string
	id   int32
}

var deterministic = pb.MarshalOptions{Deterministic: true}

func field(h hash.Hash, b []byte) {
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(b))))
	h.Write(b)
}

func FingerprintSim(tree fs.FS, db *ItemDatabase, class string, directories map[string]string) (*SimIdentity, error) {
	own, ok := directories[class]
	if !ok {
		return nil, fmt.Errorf("missing simulation directory for %s", class)
	}
	excluded := map[string]bool{"ui": true, ".git": true}
	for _, dir := range directories {
		if dir != own {
			excluded[dir] = true
		}
	}
	h := sha256.New()
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if excluded[name] {
				return fs.SkipDir
			}
			return nil
		}
		if name != "go.sum" && (strings.HasSuffix(name, "_test.go") || path.Ext(name) != ".go" && path.Ext(name) != ".proto") {
			return nil
		}
		b, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		field(h, []byte(name))
		field(h, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	globals := pb.CloneOf(db)
	globals.Items = nil
	globals.Enchants = nil
	globals.RandomSuffixes = nil
	data, err := deterministic.Marshal(globals)
	if err != nil {
		return nil, err
	}
	field(h, data)
	identity := &SimIdentity{Fingerprint: hex.EncodeToString(h.Sum(nil)), records: make(map[recordID][][32]byte)}
	add := func(kind string, id int32, m pb.Message) error {
		b, err := deterministic.Marshal(m)
		if err != nil {
			return err
		}
		k := recordID{kind, id}
		identity.records[k] = append(identity.records[k], sha256.Sum256(b))
		return nil
	}
	for _, v := range db.Items {
		if err := add("item", v.Id, v); err != nil {
			return nil, err
		}
	}
	for _, v := range db.RandomSuffixes {
		if err := add("suffix", v.Id, v); err != nil {
			return nil, err
		}
	}
	for _, v := range db.Enchants {
		if err := add("enchant", v.EffectId, v); err != nil {
			return nil, err
		}
	}
	return identity, nil
}

func (s *SimIdentity) key(kind string, req pb.Message) (string, error) {
	data, err := deterministic.Marshal(req)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	field(h, []byte(kind))
	field(h, data)
	field(h, []byte(s.Fingerprint))
	ids := map[recordID]bool{}
	add := func(kind string, id int32) {
		if id != 0 {
			ids[recordID{kind, id}] = true
		}
	}
	err = protorange.Range(req.ProtoReflect(), func(p protopath.Values) error {
		m, ok := p.Index(-1).Value.Interface().(protoreflect.Message)
		if !ok {
			return nil
		}
		switch v := m.Interface().(type) {
		case *ItemSpec:
			add("item", v.Id)
			add("suffix", v.RandomSuffix)
			add("enchant", v.Enchant)
		case *proto.BulkEnchantSlotOptions:
			for _, id := range v.EffectIds {
				add("enchant", id)
			}
		case *proto.ActionID:
			add("item", v.GetItemId())
		case *proto.ConsumesSpec:
			m.Range(func(fd protoreflect.FieldDescriptor, val protoreflect.Value) bool {
				if fd.Kind() == protoreflect.Int32Kind {
					if fd.IsList() {
						l := val.List()
						for i := 0; i < l.Len(); i++ {
							add("item", int32(l.Get(i).Int()))
						}
					} else {
						add("item", int32(val.Int()))
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	ordered := slices.SortedFunc(maps.Keys(ids), func(a, b recordID) int { return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id)) })
	for _, k := range ordered {
		field(h, []byte(k.kind))
		field(h, binary.BigEndian.AppendUint32(nil, uint32(k.id)))
		for _, digest := range s.records[k] {
			field(h, digest[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
