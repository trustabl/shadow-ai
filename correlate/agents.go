package correlate

import (
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// inputKeys are the keys of one input, by what each may do. merge keys join
// inputs into one record (a built sig key is among them), link keys only tie
// records together, weak keys never join and only let a keyless input support
// a record. sig is the key built from the input's signature and device, or "".
type inputKeys struct {
	merge, link, weak []string
	sig               string
}

// building is a record under construction. Later steps add to rec before the
// run returns it.
type building struct {
	rec     Record
	members []int    // input indexes, ascending
	own     []string // merge keys of the record that were not refused, sorted
}

// classify sorts the keys of an input. dev is the machine the input sits on,
// or nil.
func classify(in Input, dev *device) inputKeys {
	obs := in.Observation
	var k inputKeys
	consider := func(key string) {
		form, ok := schema.ParseKey(key)
		if !ok {
			return
		}
		switch form {
		case schema.KeyOAuth, schema.KeyEntraObject, schema.KeyEntraApp, schema.KeyResource, schema.KeyPlatform, schema.KeyRepo:
			k.merge = append(k.merge, key)
		case schema.KeyARN:
			if svc := arnService(key); svc == "iam" || svc == "sts" {
				k.link = append(k.link, key)
			} else {
				k.merge = append(k.merge, key)
			}
		case schema.KeyOAuthClient, schema.KeyImage, schema.KeyRepoCandidate, schema.KeyEmail, schema.KeyCred, schema.KeyGrant:
			k.link = append(k.link, key)
		case schema.KeyProcessName, schema.KeyDisplayName, schema.KeyDeviceName:
			k.weak = append(k.weak, key)
		}
	}
	for _, key := range obs.Keys {
		consider(key)
	}
	sigName := ""
	if obs.Fingerprint != "" {
		if form, ok := schema.ParseKey(obs.Fingerprint); ok {
			switch form {
			case schema.KeyOAuth, schema.KeyPlatform, schema.KeyRepo:
				k.merge = append(k.merge, obs.Fingerprint)
			case schema.KeyImage:
				k.link = append(k.link, obs.Fingerprint)
			}
		} else if fp, ok := schema.ParseFingerprint(obs.Fingerprint); ok && fp.Kind == schema.FingerprintProcess {
			sigName = fp.Signature
		}
	}
	if obs.Kind == schema.KindPart {
		if c, ok := obs.Attributes["client"].(string); ok {
			sigName = c
		}
	}
	if dev != nil && sigName != "" {
		key := schema.KeySig + ":" + sigName + "@" + dev.ID
		if form, ok := schema.ParseKey(key); ok && form == schema.KeySig {
			k.sig = key
			k.merge = append(k.merge, key)
		}
	}
	if obs.Evidence["kind"] == "workload" {
		if src, ok := obs.Evidence["source"].(string); ok {
			if name, ok := schema.RepoName(src); ok && isKeyOf(schema.KeyRepo+":"+name, schema.KeyRepoCandidate) {
				k.link = append(k.link, schema.KeyRepo+":"+name)
			}
		}
	}
	if schema.ValidPerson(obs.Person) {
		if key := schema.KeyEmail + ":" + obs.Person; isKeyOf(key, schema.KeyEmail) {
			k.link = append(k.link, key)
		}
	}

	// Code names the agent by its repo: its other ranked keys are links.
	// A machine-side input with a signature names it by that: its grant keys
	// are links.
	var kept []string
	for _, key := range k.merge {
		form, _ := schema.ParseKey(key)
		switch {
		case hasForm(k.merge, schema.KeyRepo) && form != schema.KeyRepo:
			k.link = append(k.link, key)
		case k.sig != "" && form == schema.KeyOAuth:
			k.link = append(k.link, key)
		default:
			kept = append(kept, key)
		}
	}
	k.merge = kept
	if hasForm(k.merge, schema.KeyRepo) {
		k.sig = ""
	}
	k.merge, k.link, k.weak = sortedSet(k.merge), sortedSet(k.link), sortedSet(k.weak)
	return k
}

func isKeyOf(key, form string) bool {
	f, ok := schema.ParseKey(key)
	return ok && f == form
}

func hasForm(keys []string, form string) bool {
	return slices.ContainsFunc(keys, func(k string) bool { return isKeyOf(k, form) })
}

func sortedSet(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

// arnService is the service field of an ARN.
func arnService(arn string) string {
	parts := strings.SplitN(arn, ":", 4)
	if len(parts) < 3 {
		return ""
	}
	return parts[2]
}

// agentRank orders the merge keys: the stronger name for an agent first.
func agentRank(k string) int {
	form, _ := schema.ParseKey(k)
	switch form {
	case schema.KeyRepo:
		return 1
	case schema.KeyEntraObject:
		return 2
	case schema.KeyEntraApp:
		return 3
	case schema.KeyPlatform, schema.KeyARN, schema.KeyResource:
		return 4
	case schema.KeySig:
		return 5
	case schema.KeyOAuth:
		return 6
	}
	return 7
}

func agentScopes(k string) []scopeValue {
	form, _ := schema.ParseKey(k)
	switch form {
	case schema.KeySig:
		return []scopeValue{{"sig", k}, {"family", "install"}}
	case schema.KeyARN:
		return []scopeValue{{"arn", k}}
	case schema.KeyOAuth:
		return []scopeValue{{"oauth-address", k[strings.LastIndex(k, ":")+1:]}, {"family", "grant"}}
	}
	return nil
}

func isNodeKind(kind string) bool {
	switch kind {
	case schema.KindAgent, schema.KindPrincipal, schema.KindGrant, schema.KindControl, schema.KindPart:
		return true
	}
	return false
}

// agentJoin is the outcome of joining the inputs into records.
type agentJoin struct {
	buildings []*building // sorted by primary key
	unlisted  []int
	gaps      []string
	refused   map[string]bool
}

// joinAgents joins the inputs by their merge keys and builds one record for
// every component that holds an agent and a merge key that was not refused.
// The records have members and own keys only.
func joinAgents(inputs []Input, keys []inputKeys, deviceOf []int, b *signatures.Bundle) agentJoin {
	// Inputs with the same merge keys are one thing seen more than once (an
	// install and its parts, say), so they are one node: the key cap counts
	// the things a key would join, not how often each was seen.
	var nodes [][]int
	var keysOf [][]string
	nodeOf := map[string]int{}
	for i, in := range inputs {
		if !isNodeKind(in.Observation.Kind) || len(keys[i].merge) == 0 {
			continue
		}
		set := strings.Join(keys[i].merge, "\n")
		n, ok := nodeOf[set]
		if !ok {
			n = len(nodes)
			nodeOf[set] = n
			nodes = append(nodes, nil)
			keysOf = append(keysOf, keys[i].merge)
		}
		nodes[n] = append(nodes[n], i)
	}
	// Rank every key once: parsing a key inside the sort's comparisons
	// would repeat it many times over.
	rank := map[string]int{}
	for _, ks := range keysOf {
		for _, k := range ks {
			if _, ok := rank[k]; !ok {
				rank[k] = agentRank(k)
			}
		}
	}
	cmp := func(a, c string) int { return rank[a] - rank[c] }
	jr := guardedJoin(keysOf, cmp, agentScopes, b.KeyCap())
	out := agentJoin{gaps: jr.gaps, refused: jr.refused}

	for _, comp := range jr.comps {
		bd := &building{}
		hasAgent := false
		for _, n := range comp {
			for _, i := range nodes[n] {
				bd.members = append(bd.members, i)
				if inputs[i].Observation.Kind == schema.KindAgent {
					hasAgent = true
				}
			}
			for _, k := range keysOf[n] {
				if !jr.refused[k] {
					bd.own = append(bd.own, k)
				}
			}
		}
		if !hasAgent {
			continue
		}
		bd.own = sortedSet(bd.own)
		if len(bd.own) == 0 {
			for _, i := range bd.members {
				if inputs[i].Observation.Kind == schema.KindAgent {
					out.unlisted = append(out.unlisted, i)
				}
			}
			continue
		}
		out.buildings = append(out.buildings, bd)
	}

	// An agent with no merge key supports the one record that holds one of
	// its weak keys, on its machine when it has one. A device name says
	// nothing of which agent it is, so it does not count.
	// weakIdx lists the records that hold a weak key, and onDevice those that
	// have a member on a machine.
	weakIdx := map[string][]int{}
	onDevice := make([]map[int]bool, len(out.buildings))
	for bi, bd := range out.buildings {
		onDevice[bi] = map[int]bool{}
		seen := map[string]bool{}
		for _, m := range bd.members {
			for _, w := range keys[m].weak {
				if !seen[w] && !isKeyOf(w, schema.KeyDeviceName) {
					seen[w] = true
					weakIdx[w] = append(weakIdx[w], bi)
				}
			}
			onDevice[bi][deviceOf[m]] = true
		}
	}
	for i, in := range inputs {
		if in.Observation.Kind != schema.KindAgent || len(keys[i].merge) > 0 {
			continue
		}
		cands := map[int]bool{}
		for _, w := range keys[i].weak {
			for _, bi := range weakIdx[w] {
				if deviceOf[i] >= 0 && !onDevice[bi][deviceOf[i]] {
					continue
				}
				cands[bi] = true
			}
		}
		if len(cands) == 1 {
			for bi := range cands {
				out.buildings[bi].members = append(out.buildings[bi].members, i)
			}
		} else {
			out.unlisted = append(out.unlisted, i)
		}
	}
	for _, bd := range out.buildings {
		slices.Sort(bd.members)
	}
	slices.Sort(out.unlisted)
	primary := make(map[*building]string, len(out.buildings))
	for _, bd := range out.buildings {
		primary[bd], _ = schema.PrimaryKey(bd.own)
	}
	slices.SortFunc(out.buildings, func(a, c *building) int {
		return strings.Compare(primary[a], primary[c])
	})
	return out
}

// describe fills the fields of a record that come from its members.
func (bd *building) describe(inputs []Input, keys []inputKeys, deviceOf []int, devices []device) {
	r := &bd.rec
	r.Members = bd.members
	r.PrimaryKey, _ = schema.PrimaryKey(bd.own)
	extra := slices.Clone(bd.own)
	var fps, devs, others, srcs, obsIDs []string
	best := -1
	conn := map[string]int{}
	for _, m := range bd.members {
		obs := inputs[m].Observation
		for _, k := range keys[m].link {
			if isKeyOf(k, schema.KeyOAuthClient) || isKeyOf(k, schema.KeyImage) {
				extra = append(extra, k)
			}
		}
		for _, k := range keys[m].weak {
			if isKeyOf(k, schema.KeyProcessName) {
				extra = append(extra, k)
			}
		}
		if obs.Fingerprint != "" {
			fps = append(fps, obs.Fingerprint)
		}
		if deviceOf[m] >= 0 && devices[deviceOf[m]].Name != "" {
			devs = append(devs, devices[deviceOf[m]].Name)
			others = append(others, devices[deviceOf[m]].Others...)
		}
		srcs = append(srcs, obs.Connector)
		obsIDs = append(obsIDs, obs.ContentSHA256())
		c := min(max(obs.Confidence, 0), 100)
		if old, ok := conn[obs.Connector]; !ok || c > old {
			conn[obs.Connector] = c
		}
		if obs.Kind != schema.KindAgent {
			continue
		}
		if best < 0 || betterAgent(obs, inputs[best].Observation) {
			best = m
		}
	}
	r.Keys, r.Fingerprints, r.Devices = sortedSet(extra), sortedSet(fps), sortedSet(devs)
	r.DeviceAliases = slices.DeleteFunc(sortedSet(others), func(name string) bool { return slices.Contains(r.Devices, name) })
	r.Sources, r.Observations = sortedSet(srcs), sortedSet(obsIDs)
	o := inputs[best].Observation
	r.Name, r.AgentType, r.Layer = o.Name, o.AgentType, o.Layer
	cs := make([]int, 0, len(conn))
	for _, c := range conn {
		cs = append(cs, c)
	}
	r.Confidence = combineConfidence(cs)
}

// betterAgent reports whether a beats b as the one that names a record: more
// confidence, then the smaller name, type and layer.
func betterAgent(a, b schema.Observation) bool {
	if a.Confidence != b.Confidence {
		return a.Confidence > b.Confidence
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	if a.AgentType != b.AgentType {
		return a.AgentType < b.AgentType
	}
	return a.Layer < b.Layer
}

// combineConfidence is floor(100 * (D - P) / D) with P the product of
// (100 - c) over the confidences and D = 100^n, in exact integers.
func combineConfidence(cs []int) int {
	p, d := big.NewInt(1), big.NewInt(1)
	for _, c := range cs {
		p.Mul(p, big.NewInt(int64(100-c)))
		d.Mul(d, big.NewInt(100))
	}
	num := new(big.Int).Sub(d, p)
	num.Mul(num, big.NewInt(100))
	return int(num.Div(num, d).Int64())
}

// firstSeen is the earliest time a member gives: a grant date or a log event.
func firstSeen(inputs []Input, members []int) time.Time {
	var best int64
	take := func(v any) {
		s, ok := v.(string)
		if !ok {
			return
		}
		if ms := schema.Millis(s); ms != 0 && (best == 0 || ms < best) {
			best = ms
		}
	}
	for _, m := range members {
		obs := inputs[m].Observation
		if obs.Kind == schema.KindGrant {
			take(obs.Attributes["granted_at"])
		}
		switch obs.Evidence["kind"] {
		case "oauth_grant":
			take(obs.Evidence["granted_at"])
		case "log_event":
			take(obs.Evidence["at"])
		}
	}
	if best == 0 {
		return time.Time{}
	}
	return time.UnixMilli(best).UTC()
}

// identify gives every record its id through the state, in one call.
func identify(bs []*building, inputs []Input, devices []device, st *state.State, at time.Time) error {
	if len(bs) == 0 {
		return nil
	}
	aliasesOf := map[string][]string{}
	for _, d := range devices {
		aliasesOf[d.ID] = d.Aliases
	}
	recs := make([]state.Record, len(bs))
	for i, bd := range bs {
		ks := slices.Clone(bd.own)
		for _, k := range bd.own {
			if !isKeyOf(k, schema.KeySig) {
				continue
			}
			rest := strings.TrimPrefix(k, schema.KeySig+":")
			at := strings.LastIndex(rest, "@")
			for _, a := range aliasesOf[rest[at+1:]] {
				ks = append(ks, schema.KeySig+":"+rest[:at]+"@"+a)
			}
		}
		recs[i] = state.Record{Keys: sortedSet(ks), FirstSeen: firstSeen(inputs, bd.members)}
	}
	ids, err := st.IdentifyAgents(at, recs)
	if err != nil {
		return err
	}
	for i, bd := range bs {
		bd.rec.ID, bd.rec.Aliases, bd.rec.FirstSeen = ids[i].ID, ids[i].Aliases, ids[i].FirstSeen
	}
	return nil
}
