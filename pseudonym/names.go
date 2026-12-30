package pseudonym

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// spelling is how freely a name may be written in a text and still be found.
type spelling int

const (
	// anyWay: dana.smith, Dana Smith, danaSmith, DANA_SMITH.
	anyWay spelling = iota
	// closely: joined up or with capitals, as in will.page, willPage or Will
	// Page. "The next pass will page" is not a name.
	closely
	// exactly: only as it was learned. HR owner is not a way to write hr.owner.
	exactly
)

// known is a name the run knows, kept by its squeezed spelling.
type known struct {
	how spelling
	// words is how many words it was learned in.
	words int
	// machines are the machine names it is a spelling of, in order. A person's
	// name has none.
	machines []string
}

// fixed is a name found only in the one spelling it has.
type fixed struct {
	text    string // in lower case
	machine bool
}

// names is what a Replacer looks for in a text. It is built from sets, so the
// order in which names were learned changes nothing.
type names struct {
	by map[string]known
	// fixed is the names with one spelling, by their first token.
	fixed map[string][]fixed
	// given is the ordinary words and the words of products that are somebody's
	// first name in this run.
	given map[string]bool
	// starts is the first two letters of every name, to pass over the rest fast.
	starts map[string]bool
	// longest is the size of the longest name.
	longest int
	// sizes are the sizes of the names of eight letters or more, longest first.
	// Those are looked for inside a word too.
	sizes []int
}

// minInside is the fewest letters a name needs to be looked for inside a word.
const minInside = 8

func (r *Replacer) ordinary(w string) bool { return ordinaryWords[w] || r.products[w] }

// rebuild makes the names again from everything learned.
func (r *Replacer) rebuild() {
	r.stale = false
	r.names = names{by: map[string]known{}, fixed: map[string][]fixed{}, given: map[string]bool{}, starts: map[string]bool{}}
	domains := map[string]int{}
	for a := range r.addresses {
		_, domain, _ := strings.Cut(a, "@")
		domains[domain]++
	}
	// The words of a mail domain that several people share are the company's:
	// acme@acme.test is its inbox and not somebody called Acme.
	r.company = map[string]bool{}
	for domain, people := range domains {
		if people < 2 {
			continue
		}
		for _, t := range split(domain) {
			r.company[t.fold] = true
		}
	}
	// So is a word that several people have in their names and that a repo or a
	// tenant is called after: Dana Smith - Acme.
	shared := map[string]int{}
	for n := range r.people {
		for _, w := range wordsOf(n) {
			shared[w]++
		}
	}
	for w, people := range shared {
		if people >= 3 && r.places[w] {
			r.company[w] = true
		}
	}
	for a := range r.addresses {
		local, domain, _ := strings.Cut(a, "@")
		local, _, _ = strings.Cut(local, "+")
		if isProgram(local, domain) {
			r.addWhole(local)
			continue
		}
		r.addPerson(local)
	}
	for a := range r.accounts {
		if isProgram(a, "") {
			r.addWhole(a)
			continue
		}
		r.addPerson(a)
	}
	for n := range r.people {
		if words := wordsOf(n); isProgram(n, "") || r.howSpelled(words) == exactly {
			continue
		}
		r.addPerson(n)
	}
	for n := range r.said {
		r.addPerson(n)
	}
	r.addMachines()

	sizes := map[int]bool{}
	for k, e := range r.names.by {
		r.names.longest = max(r.names.longest, len(k))
		if len(k) >= 2 {
			r.names.starts[k[:2]] = true
		}
		if len(k) >= minInside && len(e.machines) == 0 {
			sizes[len(k)] = true
		}
	}
	for n := range sizes {
		r.names.sizes = append(r.names.sizes, n)
	}
	slices.Sort(r.names.sizes)
	slices.Reverse(r.names.sizes)
	// A person's comes first where a machine has the same name.
	for _, list := range r.names.fixed {
		slices.SortFunc(list, func(a, b fixed) int {
			return cmp.Or(cmp.Compare(a.text, b.text), cmp.Compare(asInt(a.machine), asInt(b.machine)))
		})
	}
}

func asInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// programWords show that an account is a program's, when it starts or ends with
// one: svc-nightly-report, deploy-bot. Its other words name what it does.
var programWords = readWords("svc service services serviceaccount sa bot robot daemon automation runner ci cron system noreply app apps api")

func isProgram(account, domain string) bool {
	if strings.HasSuffix(domain, "gserviceaccount.com") {
		return true
	}
	toks := split(account)
	return len(toks) > 1 && (programWords[toks[0].fold] || programWords[toks[len(toks)-1].fold])
}

// howSpelled says how freely a name of these words may be written.
func (r *Replacer) howSpelled(words []string) spelling {
	name := false
	for _, w := range words {
		switch {
		case len(w) < 2 || isNumber(w):
		case !r.ordinary(w):
			return anyWay
		case wordNames[w]:
			name = true
		}
	}
	if name {
		return closely
	}
	return exactly
}

func isNumber(w string) bool { return w != "" && w[0] >= '0' && w[0] <= '9' }

// add keeps the name of these words, written as text where it was learned. A
// machine's name comes with the machine.
func (r *Replacer) add(words []string, text, machine string) {
	key := strings.Join(words, "")
	if len(key) < 2 || isNumber(key) && !strings.ContainsFunc(key, unicode.IsLetter) {
		return
	}
	how := r.howSpelled(words)
	if how == exactly || r.ordinary(key) {
		// One ordinary word is no name to look for, and two are one only as
		// they were written.
		if len(words) > 1 && len(text) > 2 {
			f := fixed{strings.ToLower(text), machine != ""}
			if list := r.names.fixed[words[0]]; !slices.Contains(list, f) {
				r.names.fixed[words[0]] = append(list, f)
			}
		}
		return
	}
	n := known{how: how, words: len(words)}
	if machine != "" {
		n.machines = []string{machine}
	}
	old, ok := r.names.by[key]
	switch {
	case !ok:
	case machine != "" && len(old.machines) == 0:
		return // it is a person's name too, and that is what it reads as
	case machine == "" && len(old.machines) > 0:
	default:
		n.how, n.words = min(n.how, old.how), max(n.words, old.words)
		n.machines = append(n.machines, old.machines...)
		slices.Sort(n.machines)
		n.machines = slices.Compact(n.machines)
	}
	r.names.by[key] = n
}

// addWhole keeps a name in one piece, in its own spelling when it is written in
// ordinary words.
func (r *Replacer) addWhole(n string) {
	if words := wordsOf(n); len(words) > 1 {
		r.names.fixed[words[0]] = append(r.names.fixed[words[0]], fixed{text: strings.ToLower(n)})
	}
}

func wordsOf(n string) []string {
	var out []string
	for _, t := range split(n) {
		out = append(out, t.fold)
	}
	return out
}

// addPerson keeps a person's name: whole, word by word, and in the short forms
// that make a user name of it.
func (r *Replacer) addPerson(n string) {
	toks := split(n)
	if len(toks) == 0 {
		return
	}
	if toks[0].random && toks[0].from == 0 && !strings.ContainsAny(n, " .") {
		r.ids[strings.ToLower(n)] = kindName
		return
	}
	words := wordsOf(n)
	if len(words) == 1 && r.company[words[0]] {
		return // a shared account called after the company
	}
	r.add(words, n, "")
	if plain := wordsOf(withoutUmlauts(n)); !slices.Equal(plain, words) {
		r.add(plain, withoutUmlauts(n), "")
	}
	var parts []string
	for i, t := range toks {
		switch {
		case !t.letters:
		case i > 0 && len(parts) > 0 && irish(n, toks, i):
			parts[len(parts)-1] += t.fold
		default:
			parts = append(parts, t.fold)
		}
	}
	for _, w := range parts {
		if len(w) >= 2 && !r.company[w] {
			r.add([]string{w}, "", "")
			if plain := withoutUmlauts(w); plain != w {
				r.add([]string{plain}, "", "")
			}
		}
	}
	if len(parts) == 0 {
		return
	}
	first, last := parts[0], parts[len(parts)-1]
	if wordNames[first] || r.products[first] {
		r.names.given[first] = true
	}
	if len(parts) < 2 || r.howSpelled(parts) == exactly {
		return
	}
	forms := [][]string{{first, last}, {last, first}, {first[:1], last}, {last, first[:1]}}
	if last[0] != 's' { // danas is Dana's
		forms = append(forms, []string{first, last[:1]})
	}
	for _, form := range forms {
		if utf8.ValidString(strings.Join(form, "")) && len(form[0])+len(form[1]) >= 4 {
			r.add(form, "", "")
		}
	}
}

// umlauts are written with an e in an address and often without in a name.
var umlauts = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u")

func withoutUmlauts(w string) string { return umlauts.Replace(w) }

// ownMachine is a machine's name that says whose it is. macOS makes one from the
// owner's first name: sams-macbook-pro.
var (
	ownMachine  = regexp.MustCompile(`^([a-z]{3,}?)-?s-(?:macbook|mbp|mba|imac|mac|air|pc|iphone|ipad|desktop|workstation|notebook|lap[a-z]{3}|thinkpad|surface|xps)\b`)
	nearMachine = regexp.MustCompile(`^([a-z]{3,})-(?:macbook|mbp|mba|imac|mac|pc|win10|win11|desktop|workstation|notebook|lap[a-z]{3}|thinkpad|surface|xps)\b`)
)

// addMachines keeps the machines' names, and the names of the people that some
// of them are called after.
func (r *Replacer) addMachines() {
	firsts := map[string]int{}
	for m := range r.machines {
		if n := nearMachine.FindStringSubmatch(m); n != nil {
			firsts[n[1]]++
		}
	}
	for m := range r.machines {
		label := strings.TrimSuffix(m, localSuffix.FindString(m))
		if host, _, ok := strings.Cut(label, "."); ok {
			r.addWhole2(label)
			label = host
		}
		r.add(wordsOf(label), label, label)
		if n := ownMachine.FindStringSubmatch(m); n != nil {
			r.addOwner(n[1])
			r.addOwner(n[1] + "s")
		} else if n := nearMachine.FindStringSubmatch(m); n != nil && firsts[n[1]] == 1 {
			// A word that several machines start with is the company's.
			r.addOwner(n[1])
		}
	}
}

func (r *Replacer) addOwner(w string) {
	if !r.company[w] && !r.places[w] {
		r.add([]string{w}, "", "")
	}
}

// addWhole2 keeps a machine's name with its domain.
func (r *Replacer) addWhole2(m string) {
	words := wordsOf(m)
	r.names.fixed[words[0]] = append(r.names.fixed[words[0]], fixed{text: m, machine: true})
}

// person reports whether a squeezed name is a person's.
func (n names) person(key string) bool {
	k, ok := n.by[key]
	return ok && len(k.machines) == 0
}

// learnSaid keeps the names that a text gives to people nobody told the run of:
// "Kevin's helper". It leaves out products, companies and ordinary words.
func (r *Replacer) learnSaid(s string) {
	if !strings.ContainsAny(s, "'’") {
		return
	}
	toks := split(s)
	for i, t := range toks {
		if !t.letters || t.random || !possessive(s, toks, i) {
			continue
		}
		from := i
		for from > 0 && toks[from-1].letters && (toks[from-1].to == toks[from].from || irish(s, toks, from)) {
			from-- // McDonald, O'Brien
		}
		word := joined(toks[from : i+1])
		var before string
		if from > 0 && s[toks[from-1].to:toks[from].from] == " " && toks[from].capital {
			if b := toks[from-1]; b.letters && b.capital && len(b.fold) > 1 && !b.random && !r.notAPerson(b.fold) {
				before = b.fold
			}
		}
		switch {
		case !r.notAPerson(word):
			if len(word) < 3 && !toks[from].capital {
				continue
			}
			r.said[word] = true
			if before != "" {
				r.said[before+" "+word] = true
			}
		case before != "" && wordNames[word]:
			r.said[before+" "+word] = true // Kevin Park's
		}
	}
}

// notAPerson reports whether a word with 's names something else: a customer's,
// Acme's, Claude's.
func (r *Replacer) notAPerson(w string) bool {
	if r.ordinary(w) || r.company[w] || r.places[w] {
		return true
	}
	one, ok := strings.CutSuffix(w, "s")
	return ok && r.ordinary(one)
}

func joined(toks []token) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.fold)
	}
	return b.String()
}

// possessive reports whether the token i is followed by 's, or is a capitalized
// word that ends with s and is followed by an apostrophe, as in Chris' notes.
func possessive(s string, toks []token, i int) bool {
	rest := s[toks[i].to:]
	mark := apostrophe(rest)
	if mark == 0 {
		return false
	}
	if i+1 < len(toks) && toks[i+1].fold == "s" && toks[i+1].from == toks[i].to+mark {
		after, _ := utf8.DecodeRuneInString(s[toks[i+1].to:])
		return !unicode.IsLetter(after) && !unicode.IsDigit(after)
	}
	return toks[i].capital && strings.HasSuffix(toks[i].fold, "s") && len(toks[i].fold) > 3 &&
		strings.HasPrefix(rest[mark:], " ") && strings.Count(s, "'")+strings.Count(s, "’") == 1
}

// apostrophe is the size of the apostrophe s starts with, or 0.
func apostrophe(s string) int {
	switch {
	case strings.HasPrefix(s, "'"):
		return 1
	case strings.HasPrefix(s, "’"):
		return len("’")
	}
	return 0
}

// irish reports whether the token before i belongs to it, as in O'Brien.
func irish(s string, toks []token, i int) bool {
	b := toks[i-1]
	return (b.fold == "o" || b.fold == "d") && toks[i].from-b.to == apostrophe(s[b.to:])
}
