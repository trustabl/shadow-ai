package correlate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

var ownerWords = []string{"device_owner", "oauth_consent", "delegated_grant", "key_creator", "resource_tag",
	"cloudtrail_creator", "registry", "codeowners", "home_account", "committer"}

// viaPersonDomain is the claim of an address matched by a person domain. It is
// written to an entry as device_owner.
const viaPersonDomain = "person_domain"

// checkClaim refuses a claim a source could not honestly make. A zero claim is
// fine.
func checkClaim(c Claim) error {
	if c == (Claim{}) {
		return nil
	}
	if c.Via != viaPersonDomain && !slices.Contains(ownerWords, c.Via) {
		return fmt.Errorf("owner claim has an unknown via %q", c.Via)
	}
	if c.Person != "" && !schema.ValidAddress(c.Person) {
		return fmt.Errorf("owner claim has an invalid person")
	}
	if c.Account != "" {
		if _, ok := schema.ParseKey("process-name:" + c.Account); !ok {
			return fmt.Errorf("owner claim has an invalid account")
		}
		if c.Via != "home_account" && c.Via != viaPersonDomain {
			return fmt.Errorf("owner claim gives an account with via %s", c.Via)
		}
	}
	if c.Person == "" && c.Account == "" {
		return fmt.Errorf("owner claim names no one")
	}
	if c.Via == viaPersonDomain && c.Person == "" {
		return fmt.Errorf("a person_domain claim needs a person")
	}
	return nil
}

// ownerClaim is one statement of who owns a record, with its rank.
type ownerClaim struct {
	rank                 int
	via, person, account string
	from                 []int // the inputs that make it
}

func rankOf(via string) int {
	switch via {
	case "device_owner", viaPersonDomain:
		return 2
	case "oauth_consent", "delegated_grant":
		return 3
	case "key_creator":
		return 4
	case "resource_tag", "cloudtrail_creator", "registry":
		return 5
	case "codeowners":
		return 6
	case "home_account":
		return 7
	}
	return 8
}

func newClaim(via, person, account string, from ...int) ownerClaim {
	return ownerClaim{rank: rankOf(via), via: via, person: person, account: account, from: from}
}

// betterClaim reports whether a beats b: the lower rank, then one with a
// person, then the smaller person, account and via.
func betterClaim(a, b ownerClaim) bool {
	if a.rank != b.rank {
		return a.rank < b.rank
	}
	if (a.person != "") != (b.person != "") {
		return a.person != ""
	}
	if a.person != b.person {
		return a.person < b.person
	}
	if a.account != b.account {
		return a.account < b.account
	}
	return a.via < b.via
}

// bestClaim is the claim that wins, made by every input that names the same owner.
func bestClaim(cs []ownerClaim) (ownerClaim, bool) {
	var best ownerClaim
	found := false
	for _, c := range cs {
		if !found || betterClaim(c, best) {
			best, found = c, true
		}
	}
	var from []int
	for _, c := range cs {
		if c.person == best.person && (c.person != "" || c.account == best.account) {
			from = append(from, c.from...)
		}
	}
	slices.Sort(from)
	best.from = slices.Compact(from)
	return best, found
}

// owner is the schema's form of a claim.
func (c ownerClaim) owner() *schema.Owner {
	o := &schema.Owner{Via: c.via, Strength: "strong"}
	if c.via == viaPersonDomain {
		o.Via = "device_owner"
	}
	if c.via == "home_account" || c.via == "committer" {
		o.Strength = "weak"
	}
	if c.person != "" {
		o.Person = c.person
	} else {
		o.Account = c.account
	}
	return o
}

// roleOf is what an agent observation of a platform says its person is to the
// agent: "owner", else "sponsor", else "key-holder" (the person who holds the
// agent's API key), else "device-owner" (the person whose machine it is on), else
// "". Only a platform that names people by role has one, so any other source's
// person is never taken for an owner here.
func roleOf(obs schema.Observation) string {
	if obs.Evidence["kind"] != "platform_record" {
		return ""
	}
	has := func(role string) bool {
		switch roles := obs.Evidence["person_roles"].(type) {
		case []string:
			return slices.Contains(roles, role)
		case []any: // decoded from a report
			return slices.Contains(roles, any(role))
		}
		return false
	}
	for _, role := range []string{"owner", "sponsor", "key-holder", "device-owner"} {
		if has(role) {
			return role
		}
	}
	return ""
}

// claimsOf lists what the members of a record say about its owner. The people
// a platform's registry names count as one source: its sponsors make a claim
// only when it names no owner.
func claimsOf(bd *building, inputs []Input, keys []inputKeys, deviceOf []int, devices []device) []ownerClaim {
	var out, sponsors []ownerClaim
	hasOwner := false
	for _, m := range bd.members {
		in := inputs[m]
		obs := in.Observation
		if deviceOf[m] >= 0 && devices[deviceOf[m]].Owner != "" {
			d := devices[deviceOf[m]]
			out = append(out, newClaim("device_owner", d.Owner, "", d.NamedBy...))
		}
		if in.Owner.Via != "" {
			out = append(out, newClaim(in.Owner.Via, in.Owner.Person, in.Owner.Account, m))
			continue
		}
		grantVia := "oauth_consent"
		if obs.Connector == "entra" {
			grantVia = "delegated_grant"
		}
		if obs.Kind == schema.KindGrant {
			if p, ok := obs.Attributes["person"].(string); ok && schema.ValidAddress(p) {
				out = append(out, newClaim(grantVia, p, "", m))
			}
		}
		for _, k := range slices.Concat(keys[m].merge, keys[m].link) {
			if isKeyOf(k, schema.KeyOAuth) {
				if p := k[strings.LastIndex(k, ":")+1:]; schema.ValidAddress(p) {
					out = append(out, newClaim(grantVia, p, "", m))
				}
			}
		}
		if obs.Kind == schema.KindAgent && obs.Person != "" && schema.ValidAddress(obs.Person) {
			role := roleOf(obs)
			switch {
			case role == "owner":
				hasOwner = true
				out = append(out, newClaim("registry", obs.Person, "", m))
			case role == "sponsor":
				sponsors = append(sponsors, newClaim("registry", obs.Person, "", m))
			case role == "key-holder":
				out = append(out, newClaim("key_creator", obs.Person, "", m))
			case role == "device-owner":
				out = append(out, newClaim("device_owner", obs.Person, "", m))
			case hasForm(keys[m].merge, schema.KeyRepo):
				out = append(out, newClaim("codeowners", obs.Person, "", m))
			case deviceOf[m] >= 0:
				out = append(out, newClaim("home_account", obs.Person, "", m))
			}
		}
	}
	if !hasOwner {
		out = append(out, sponsors...)
	}
	return out
}
