package code

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// maxAuthorCommits is how many of a repo's newest commits are asked who wrote
// them.
const maxAuthorCommits = 20000

// named is whom a repo names. Its JSON reads like a service's answer.
type named struct {
	Authors []author `json:"authors,omitempty"`
	Owners  []owner  `json:"owners,omitempty"`
}

type author struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// owner is an address or an account in CODEOWNERS. As a login the account is
// never taken for a team's, whatever is in it: @dana-smith_acme.
type owner struct {
	Email string `json:"email,omitempty"`
	Login string `json:"login,omitempty"`
}

// tell gives the people the repo names to heard, as Options.Heard says.
func (o *ownerLookup) tell(heard func(body []byte)) {
	n := named{Owners: o.owners}
	if o.git != nil && o.gitOK {
		n.Authors = authors(o.ctx, o.git)
	}
	if len(n.Authors)+len(n.Owners) == 0 {
		return
	}
	if body, err := json.Marshal(n); err == nil {
		heard(body)
	}
}

// authors gives who wrote the newest commits, each once. It gives none for a repo
// with no commits and where git fails. Bots have no address of a person.
func authors(ctx context.Context, g *gitRunner) []author {
	out, err := g.output(ctx, "log", "-n", strconv.Itoa(maxAuthorCommits), "--format=%an%x00%ae")
	if err != nil {
		return nil
	}
	var list []author
	seen := map[author]bool{}
	for line := range bytes.Lines(out) {
		name, email, ok := strings.Cut(strings.TrimSpace(string(line)), "\x00")
		a := author{Name: name, Email: email}
		if ok && !seen[a] && !strings.Contains(email, "[bot]") {
			seen[a] = true
			list = append(list, a)
		}
	}
	return list
}

// namedOwners gives every address and account in a CODEOWNERS file, also in the
// lines that own no file here. A team, as in @acme/platform, is no person.
func namedOwners(data []byte) []owner {
	var list []owner
	seen := map[string]bool{}
	for line := range bytes.Lines(data) {
		for _, f := range strings.Fields(string(line)) {
			if strings.HasPrefix(f, "#") {
				break
			}
			account, isAccount := strings.CutPrefix(f, "@")
			if !strings.Contains(f, "@") || isAccount && strings.Contains(account, "/") || seen[account] {
				continue
			}
			seen[account] = true
			if isAccount {
				list = append(list, owner{Login: account})
			} else {
				list = append(list, owner{Email: account})
			}
		}
	}
	return list
}
