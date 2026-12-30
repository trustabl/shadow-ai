package correlate

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// held is every key a record holds: its own merge keys, the link keys of its
// members and the merge keys that were refused.
func (bd *building) held(keys []inputKeys, refused map[string]bool) []string {
	held := slices.Clone(bd.own)
	for _, m := range bd.members {
		held = append(held, keys[m].link...)
		for _, k := range keys[m].merge {
			if refused[k] {
				held = append(held, k)
			}
		}
	}
	return sortedSet(held)
}

// repoNamed lists the host/path of the repo-candidate keys among keys.
func repoNamed(keys []string) []string {
	var out []string
	for _, k := range keys {
		if isKeyOf(k, schema.KeyRepoCandidate) {
			out = append(out, strings.TrimPrefix(k, schema.KeyRepo+":"))
		}
	}
	return out
}

// isCodeLink reports whether a shared key of this form ties a record to the
// code that built it. A person, a credential, a grant or a named repo does
// not: they stay in the links of a run but never lend a repo or an owner.
func isCodeLink(key string) bool {
	form, ok := schema.ParseKey(key)
	if !ok {
		return false
	}
	switch form {
	case schema.KeyImage, schema.KeyOAuthClient, schema.KeyResource, schema.KeyARN,
		schema.KeyPlatform, schema.KeyEntraObject, schema.KeyEntraApp:
		return true
	}
	return false
}

// settleOwners gives every record its owner, owner check and repo. Code has
// its own; a record that is not code also learns the repo of the code it is
// linked to, and borrows its owner when it has none. A record is linked to
// code when they share a key of a code link form (see isCodeLink) or when
// one of its members names the code's repo.
func settleOwners(bs []*building, inputs []Input, keys []inputKeys, deviceOf []int, devices []device, refused map[string]bool) {
	linkKeys := make([][]string, len(bs)) // held keys of a code link form
	code := make([]string, len(bs))       // the repo of a code record, else ""
	winner := make([]*ownerClaim, len(bs))
	checked := make([]bool, len(bs))
	looked := make([][]int, len(bs)) // the inputs that looked for an owner
	codeByKey := map[string][]int{}  // code link key -> code records holding it
	codeByRepo := map[string][]int{} // repo -> code records of it
	for i, bd := range bs {
		for _, k := range bd.held(keys, refused) {
			if isCodeLink(k) {
				linkKeys[i] = append(linkKeys[i], k)
			}
		}
		for _, k := range bd.own {
			if !isKeyOf(k, schema.KeyRepo) {
				continue
			}
			if fp, ok := schema.ParseFingerprint(k); ok && (code[i] == "" || fp.Repo < code[i]) {
				code[i] = fp.Repo
			}
		}
		if c, ok := bestClaim(claimsOf(bd, inputs, keys, deviceOf, devices)); ok {
			winner[i] = &c
			checked[i] = true
		}
		for _, m := range bd.members {
			if inputs[m].OwnerLooked {
				checked[i] = true
				looked[i] = append(looked[i], m)
			}
		}
		bd.rec.Repo = code[i]
		if code[i] != "" {
			codeByRepo[code[i]] = append(codeByRepo[code[i]], i)
			for _, k := range linkKeys[i] {
				codeByKey[k] = append(codeByKey[k], i)
			}
		}
	}
	leadsByKey := map[string][]int{} // code link key -> leads holding it
	for i, in := range inputs {
		if in.Observation.Kind != schema.KindLead {
			continue
		}
		for _, k := range keys[i].link {
			if isCodeLink(k) {
				leadsByKey[k] = append(leadsByKey[k], i)
			}
		}
	}
	// Decide every record from the code's own owner, never from one that was
	// borrowed.
	ownWinner := slices.Clone(winner)
	ownChecked := slices.Clone(checked)
	ownLooked := slices.Clone(looked)
	for i, bd := range bs {
		if code[i] != "" {
			continue
		}
		var named []string
		for _, m := range bd.members {
			named = append(named, repoNamed(keys[m].link)...)
		}
		repos := slices.Clone(named)
		linkedTo := map[int]bool{}
		for _, k := range linkKeys[i] {
			for _, j := range codeByKey[k] {
				linkedTo[j] = true
			}
		}
		for _, r := range named {
			for _, j := range codeByRepo[r] {
				linkedTo[j] = true
			}
		}
		var linked []ownerClaim
		for j := range linkedTo {
			repos = append(repos, code[j])
			if ownWinner[j] != nil {
				linked = append(linked, *ownWinner[j])
			}
			if ownChecked[j] {
				checked[i] = true
				looked[i] = slices.Concat(looked[i], ownLooked[j])
			}
		}
		leads := map[int]bool{}
		for _, k := range linkKeys[i] {
			for _, l := range leadsByKey[k] {
				leads[l] = true
			}
		}
		for l := range leads {
			repos = append(repos, repoNamed(keys[l].link)...)
		}
		if len(repos) > 0 {
			bd.rec.Repo = slices.Min(repos)
		}
		if winner[i] == nil {
			if c, ok := bestClaim(linked); ok {
				winner[i] = &c
			}
		}
	}
	for i, bd := range bs {
		if winner[i] != nil {
			bd.rec.Owner, bd.rec.OwnerFrom = winner[i].owner(), winner[i].from
		} else if len(looked[i]) > 0 {
			slices.Sort(looked[i])
			bd.rec.OwnerFrom = slices.Compact(looked[i])
		}
		bd.rec.OwnerChecked = checked[i]
	}
}
