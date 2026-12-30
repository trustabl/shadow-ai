package correlate

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// device is one machine, found from the inputs that see it. The id of a weak
// device is built from its source, name and keys and is not kept by state: it
// changes when its source starts sending a key.
type device struct {
	ID      string
	Aliases []string
	Name    string   // the one name the report shows for it, or ""
	Others  []string // the other names its sources give it, sorted
	Owner   string   // smallest address among the owner attributes of its device inputs, or ""
	NamedBy []int    // the inputs that give it this owner, ascending
	Weak    bool
}

// allFUUID is the UUID some firmware reports when it has none.
const allFUUID = "ffffffff-ffff-ffff-ffff-ffffffffffff"

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// junkDeviceKeys gives the serial and UUID keys of every junk value the
// bundle lists.
func junkDeviceKeys(b *signatures.Bundle) map[string]bool {
	junk := map[string]bool{
		schema.KeyDeviceUUID + ":" + hashHex(allFUUID): true,
	}
	for _, v := range b.Correlation.JunkValues {
		junk[schema.KeyDeviceSerial+":"+hashHex(strings.ToUpper(strings.TrimSpace(v)))] = true
		junk[schema.KeyDeviceUUID+":"+hashHex(strings.ToLower(strings.TrimSpace(v)))] = true
	}
	return junk
}

// strongDeviceKeys are the serial, UUID and MDM keys of an observation that
// survive the junk guard, sorted.
func strongDeviceKeys(keys []string, b *signatures.Bundle, junk map[string]bool) []string {
	var out []string
	for _, k := range keys {
		form, ok := schema.ParseKey(k)
		if !ok || junk[k] {
			continue
		}
		switch form {
		case schema.KeyDeviceSerial, schema.KeyDeviceUUID:
			out = append(out, k)
		case schema.KeyDeviceMDM:
			rest := strings.TrimPrefix(k, schema.KeyDeviceMDM+":")
			_, id, _ := strings.Cut(rest, ":")
			if !b.IsJunkDeviceValue(id) {
				out = append(out, k)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// deviceName is the name of the machine an observation sits on.
func deviceName(obs schema.Observation) string {
	if name := schema.MachineOf(obs.Source); validDeviceName(name) {
		return name
	}
	best := ""
	for _, k := range obs.Keys {
		if v, ok := strings.CutPrefix(k, schema.KeyDeviceName+":"); ok && validDeviceName(v) && (best == "" || v < best) {
			best = v
		}
	}
	return best
}

// machineScan is the source that runs on the machine itself.
const machineScan = "endpoint"

// namesOf picks the one name the report shows for a machine, and gives its
// other names in order. by holds the sources that give each name: they can name
// one machine differently, and every name would read as a machine of its own.
// The name its own scan gives comes first. Then the name the fewest machines
// have, as on counts them, because many machines keep the name they came with.
// Then the name most sources give, then the first in order.
func namesOf(by map[string][]string, on map[string]int) (string, []string) {
	names := slices.Sorted(maps.Keys(by))
	if len(names) == 0 {
		return "", nil
	}
	scanned := func(name string) int {
		if slices.Contains(by[name], machineScan) {
			return 1
		}
		return 0
	}
	first := slices.MaxFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(scanned(a), scanned(b)), cmp.Compare(on[b], on[a]),
			cmp.Compare(len(sortedSet(by[a])), len(sortedSet(by[b]))))
	})
	return first, slices.DeleteFunc(names, func(name string) bool { return name == first })
}

// validDeviceName reports whether the schema accepts name as a device name.
func validDeviceName(name string) bool {
	if name == "" {
		return false
	}
	form, ok := schema.ParseKey(schema.KeyDeviceName + ":" + name)
	return ok && form == schema.KeyDeviceName
}

type deviceUnit struct {
	connector, name string
	keys            []string // strong, after the junk guard, sorted
}

func (u deviceUnit) id() string {
	return u.connector + "\x00" + u.name + "\x00" + strings.Join(u.keys, "\x00")
}

func deviceKeyRank(k string) int {
	switch {
	case strings.HasPrefix(k, schema.KeyDeviceSerial+":"):
		return 0
	case strings.HasPrefix(k, schema.KeyDeviceUUID+":"):
		return 1
	}
	return 2
}

func deviceScopes(k string) []scopeValue {
	switch deviceKeyRank(k) {
	case 0:
		return []scopeValue{{schema.KeyDeviceSerial, k}}
	case 1:
		return []scopeValue{{schema.KeyDeviceUUID, k}}
	}
	if form, ok := schema.ParseKey(k); ok && form == schema.KeyDeviceMDM {
		rest := strings.TrimPrefix(k, schema.KeyDeviceMDM+":")
		provider, _, _ := strings.Cut(rest, ":")
		return []scopeValue{{schema.KeyDeviceMDM + ":" + provider, k}}
	}
	return nil
}

// resolveDevices finds the machine of every input. State holds the ids of
// strong devices after this call, whatever happens later in a run. deviceOf[i] indexes
// devices, or is -1 when input i is not machine-side. devices are sorted by
// ID. gaps is a sorted set.
func resolveDevices(inputs []Input, b *signatures.Bundle, st *state.State, at time.Time) (deviceOf []int, devices []device, gaps []string, err error) {
	junk := junkDeviceKeys(b)

	unitOf := make([]int, len(inputs))
	var units []deviceUnit
	index := map[string]int{}
	for i, in := range inputs {
		unitOf[i] = -1
		obs := in.Observation
		u := deviceUnit{connector: obs.Connector, name: deviceName(obs), keys: strongDeviceKeys(obs.Keys, b, junk)}
		if u.name == "" && len(u.keys) == 0 {
			continue
		}
		id := u.id()
		j, ok := index[id]
		if !ok {
			j = len(units)
			index[id] = j
			units = append(units, u)
		}
		unitOf[i] = j
	}
	// Order the units so that node numbers do not depend on input order.
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return strings.Compare(units[a].id(), units[b].id()) })
	rank := make([]int, len(units))
	sorted := make([]deviceUnit, len(units))
	for pos, old := range order {
		rank[old] = pos
		sorted[pos] = units[old]
	}
	units = sorted

	keysOf := make([][]string, len(units))
	for i, u := range units {
		keysOf[i] = u.keys
	}
	cmp := func(a, b string) int {
		if ra, rb := deviceKeyRank(a), deviceKeyRank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	}
	jr := guardedJoin(keysOf, cmp, deviceScopes, b.KeyCap())

	// Strong components go to state in one call.
	type comp struct {
		keys   []string
		strong bool
	}
	comps := make([]comp, len(jr.comps))
	for ci, members := range jr.comps {
		var keys []string
		for _, m := range members {
			for _, k := range units[m].keys {
				if !jr.refused[k] {
					keys = append(keys, k)
				}
			}
		}
		slices.Sort(keys)
		keys = slices.Compact(keys)
		comps[ci] = comp{keys: keys, strong: len(keys) > 0}
	}
	var strongIdx []int
	for ci, c := range comps {
		if c.strong {
			strongIdx = append(strongIdx, ci)
		}
	}
	slices.SortFunc(strongIdx, func(a, b int) int { return strings.Compare(comps[a].keys[0], comps[b].keys[0]) })
	idents := make([]state.Identity, 0, len(strongIdx))
	if len(strongIdx) > 0 {
		records := make([]state.Record, len(strongIdx))
		for i, ci := range strongIdx {
			records[i] = state.Record{Keys: comps[ci].keys}
		}
		idents, err = st.IdentifyDevices(at, records)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	compDevice := make([]int, len(comps))
	for i := range compDevice {
		compDevice[i] = -1
	}
	for i, ci := range strongIdx {
		compDevice[ci] = len(devices)
		devices = append(devices, device{ID: idents[i].ID, Aliases: idents[i].Aliases})
	}
	// A unit with no strong key at all joins the strong device of its own
	// source and name when exactly one has such a unit.
	type sourceName struct{ connector, name string }
	strongOf := map[sourceName][]int{}
	for ci, c := range comps {
		if !c.strong {
			continue
		}
		seen := map[sourceName]bool{}
		for _, m := range jr.comps[ci] {
			sn := sourceName{units[m].connector, units[m].name}
			if units[m].name != "" && !seen[sn] {
				seen[sn] = true
				strongOf[sn] = append(strongOf[sn], ci)
			}
		}
	}
	for ci, c := range comps {
		if c.strong {
			continue
		}
		u := units[jr.comps[ci][0]]
		if len(u.keys) == 0 {
			if cands := strongOf[sourceName{u.connector, u.name}]; len(cands) == 1 {
				compDevice[ci] = compDevice[cands[0]]
				continue
			}
		}
		compDevice[ci] = len(devices)
		devices = append(devices, device{
			ID:   schema.DeviceID("weak|" + u.connector + "|" + u.name + "|" + strings.Join(u.keys, ",")),
			Weak: true,
		})
	}
	// Names, then sort the devices by ID and remap.
	named := make([]map[string][]string, len(devices))
	for i := range named {
		named[i] = map[string][]string{}
	}
	for ci, members := range jr.comps {
		by := named[compDevice[ci]]
		for _, m := range members {
			if name := units[m].name; name != "" {
				by[name] = append(by[name], units[m].connector)
			}
		}
	}
	// A device with no strong key can be one of the others, seen by a source
	// that knows only its name, so it is no second machine of that name.
	on := map[string]int{}
	for i, by := range named {
		if devices[i].Weak {
			continue
		}
		for name := range by {
			on[name]++
		}
	}
	for i := range devices {
		devices[i].Name, devices[i].Others = namesOf(named[i], on)
	}
	for i, in := range inputs {
		if unitOf[i] < 0 || in.Observation.Kind != schema.KindDevice {
			continue
		}
		owner, _ := in.Observation.Attributes["owner"].(string)
		if owner == "" || !schema.ValidAddress(owner) {
			continue
		}
		d := &devices[compDevice[jr.compOf[rank[unitOf[i]]]]]
		if d.Owner == "" || owner < d.Owner {
			d.Owner, d.NamedBy = owner, nil
		}
		if owner == d.Owner {
			d.NamedBy = append(d.NamedBy, i)
		}
	}
	perm := make([]int, len(devices))
	for i := range perm {
		perm[i] = i
	}
	slices.SortFunc(perm, func(a, b int) int { return strings.Compare(devices[a].ID, devices[b].ID) })
	newIdx := make([]int, len(devices))
	out := make([]device, len(devices))
	for pos, old := range perm {
		newIdx[old] = pos
		out[pos] = devices[old]
	}
	deviceOf = make([]int, len(inputs))
	for i := range inputs {
		deviceOf[i] = -1
		if unitOf[i] >= 0 {
			deviceOf[i] = newIdx[compDevice[jr.compOf[rank[unitOf[i]]]]]
		}
	}
	return deviceOf, out, jr.gaps, nil
}
