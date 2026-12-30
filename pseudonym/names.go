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
	// onItsOwn: one of denseNames, alone or before what shows that it is a name.
	onItsOwn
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
	// first name in this run, and family the ones that are a last name.
	given, family map[string]bool
	// starts is the first two letters of every name, to pass over the rest fast.
	starts map[string]bool
	// longest is the size of the longest name.
	longest int
	// sizes are the sizes of the names that are looked for anywhere inside a
	// word, longest first.
	sizes []int
}

// anywhere reports whether a name is looked for anywhere inside a word: one of
// eight letters or more, or of two characters in a script without spaces.
func anywhere(name string) bool {
	first, size := utf8.DecodeRuneInString(name)
	return len(name) >= 8 || dense(first) && len(name) > size
}

func (r *Replacer) ordinary(w string) bool { return ordinaryWords[w] || r.products[w] }

// rebuild makes the names again from everything learned.
func (r *Replacer) rebuild() {
	r.stale = false
	r.names = names{by: map[string]known{}, fixed: map[string][]fixed{}, given: map[string]bool{}, family: map[string]bool{}, starts: map[string]bool{}}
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
		for _, w := range wordsOf(ownDomain(domain)) {
			r.company[w] = true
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
		if strings.HasPrefix(domain, "users.noreply.") {
			local = strings.TrimLeft(local, "0123456789+-") // 48213+dana on GitHub, 48213-dana on GitLab
		}
		local, _, _ = strings.Cut(local, "+")
		if isProgram(local, domain) {
			r.addWhole(local)
			continue
		}
		r.addPerson(local, false)
	}
	for a := range r.accounts {
		if isProgram(a, "") {
			r.addWhole(a)
			continue
		}
		r.addPerson(a, false)
	}
	for n := range r.people {
		for _, part := range nameEnds.Split(n, -1) {
			if !isProgram(part, "") && r.howSpelled(wordsOf(part), true) != exactly {
				r.addPerson(part, true)
			}
		}
	}
	for n := range r.owners {
		if !isProgram(n, "") && !r.ofSomeTeam(wordsOf(n)) {
			r.addPerson(n, strings.Contains(n, " "))
		}
	}
	for n := range r.said {
		r.addPerson(n, false)
	}
	r.addMachines()

	sizes := map[int]bool{}
	for k, e := range r.names.by {
		r.names.longest = max(r.names.longest, len(k))
		if len(k) >= 2 {
			r.names.starts[k[:2]] = true
		}
		if len(e.machines) == 0 && e.how != onItsOwn && anywhere(k) {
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

// nameEnds is what stands between a person's name and what a company adds to it:
// Dana Smith - Acme.
var nameEnds = regexp.MustCompile(`\s+[-\x{2013}\x{2014}|/\x{00b7}]+\s+`)

// secondLevel are the names that many countries keep under their own domain.
var secondLevel = readWords("com co org net ac gov edu or ne go")

// ownDomain is the part of a domain that is its owner's: acme of acme.com.ng. Ng
// is somebody's name as well.
func ownDomain(domain string) string {
	own, top, _ := cutLast(domain, ".")
	if rest, second, ok := cutLast(own, "."); ok && len(top) == 2 && secondLevel[second] {
		return rest
	}
	return own
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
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

// groupWords are in the names of teams and companies, and in no account of a
// person.
var groupWords = readWords(`
	team teams group groups department dept squad guild tribe council community office labs inc llc ltd gmbh corp corporation company foundation
	technologies solutions consulting university institute`)

// teamWords are in the names of shared mailboxes and rooms: West Sales, Release
// Notes. A person's name in ordinary words has none of them.
var teamWords = readWords(`
	access account accounts admin admins agent agents alert alerts all analytics api app apps assistant audit automation billing board booking bot
	build business care careers center centre ci client cloud code community compliance conference contact contracts council crm customer customers
	data demo department dept design desk dev development devops digital education engineering engineers events facilities feedback finance form
	forms group groups helpdesk helper hiring hotline hr incident info information infrastructure innovation integration internal
	invoices it kitchen learning legal list lists lobby logistics machine mail mailbox maintenance management marketing meeting monitoring network
	news newsletter notes notifications office onboarding operations ops orders partner partners payable payments payroll people platform portal
	printer privacy procurement product products program programs project projects purchasing quality reception recruiting recruitment release
	releases reply reporting reports research resources response review risk room sales scanner schedule security server service services shared shop
	software staff store strategy student students studio success suggestions supply support system systems talent team teams tech technology test
	testing tests tickets tools training travel treasury update updates user users vendor vendors warehouse workflow workshop`)

// howSpelled says how freely a name of these words may be written. sure says that
// a source gave it as a person's own name: then two ordinary words are one, as in
// Blue Sky, unless one of them is a team's or a product's and none is a name, as
// in Release Notes. In an account each word has to be somebody's name too:
// early.access@ is no person.
func (r *Replacer) howSpelled(words []string, sure bool) spelling {
	name, other, team := false, 0, false
	for _, w := range words {
		switch {
		case len(w) < 2 || isNumber(w):
		case !r.ordinary(w):
			return anyWay
		case wordNames[w]:
			name = true
		default:
			other++
			team = team || teamWords[w] || r.products[w]
		}
	}
	if name && other == 0 || sure && (name || other > 1 && !team) {
		return closely
	}
	return exactly
}

// ofSomeTeam reports whether an owner of these words is a team or a company: one
// of them is a team's or the company's, or none could be a name. Two words that
// nobody knows are a first and a last name, whatever comes with them:
// dana-quill-dev, dana-quill_acme.
func (r *Replacer) ofSomeTeam(words []string) bool {
	team, name, unknown := false, false, 0
	for _, w := range words {
		switch {
		case groupWords[w]:
			return true
		case teamWords[w] || r.company[w] || r.places[w]:
			team = true
		case wordNames[w]:
			name = true
		case !r.ordinary(w) && !isNumber(w):
			unknown++
		}
	}
	return r.places[strings.Join(words, "")] || team && unknown < 2 || !name && unknown == 0
}

// ofSomeSystem reports whether what made or changed a thing is a program: its
// name is in ordinary words, and none of them is a person's or one is a team's:
// cert-manager, Power Virtual Agents.
func ofSomeSystem(name string) bool {
	person, team := false, false
	for _, w := range wordsOf(name) {
		if !ordinaryWords[w] && !isNumber(w) {
			return false
		}
		person = person || wordNames[w]
		team = team || teamWords[w] || groupWords[w] || programWords[w]
	}
	return team || !person
}

func isNumber(w string) bool { return w != "" && w[0] >= '0' && w[0] <= '9' }

// add keeps the name of these words, written as text where it was learned. A
// machine's name comes with the machine.
func (r *Replacer) add(words []string, text, machine string, how spelling) {
	key := strings.Join(words, "")
	if len(key) < 2 || isNumber(key) && !strings.ContainsFunc(key, unicode.IsLetter) {
		return
	}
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
	if how == anyWay && (denseNames[key] || twoKana.MatchString(key)) {
		how = onItsOwn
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

// addPerson keeps a person's name in every way to spell it. sure says that a
// source gave it as a person's own name.
func (r *Replacer) addPerson(n string, sure bool) {
	if words := wordsOf(n); len(words) > 1 && r.productNames[strings.Join(words, "")] {
		return // an account that is called after a product, such as Claude Code
	}
	spellings := []string{n}
	if bare := strings.TrimSpace(titles.ReplaceAllString(n, "")); strings.Contains(bare, " ") {
		spellings = append(spellings, bare)
	}
	for _, s := range slices.Clone(spellings) {
		if last, first, ok := strings.Cut(s, ", "); ok && !strings.Contains(first, ",") {
			spellings = append(spellings, first+" "+last) // Smith, Dana
		}
	}
	for _, s := range slices.Clone(spellings) {
		spellings = append(spellings, withoutUmlauts(s), withUmlauts.Replace(s))
	}
	slices.Sort(spellings)
	for _, s := range slices.Compact(spellings) {
		r.addName(s, sure)
	}
}

// titles are what people write before and after their name: Dr. Dana Smith, PhD.
var titles = regexp.MustCompile(`(?i)^(?:(?:dr|prof|mr|mrs|ms|miss|mx|sir|dame|dipl|ing|rev|herr|frau)\.?\s+)+` +
	`|(?:,?\s+(?:ph\.?\s?d|m\.?d|mba|m\.?sc|b\.?sc|jr|sr|ii|iii|iv|esq|cpa|cfa|pmp|cissp)\.?)+$`)

// Jörg is written Joerg in an address, and often Jorg.
var (
	withUmlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ø", "oe", "ü", "ue", "å", "aa",
		"a\u0308", "ae", "o\u0308", "oe", "u\u0308", "ue", "a\u030a", "aa")
	spelledOut = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u")
	aWord      = regexp.MustCompile(`\pL+`)
)

// withoutUmlauts is what is left of joerg.mueller without the letters that stand
// for the dots. Sue and Joe keep theirs: su and jo are no way to write them.
func withoutUmlauts(n string) string {
	return aWord.ReplaceAllStringFunc(n, func(w string) string {
		if short := spelledOut.Replace(w); utf8.RuneCountInString(short) >= 4 {
			return short
		}
		return w
	})
}

// addName keeps a name whole, word by word, and in the short forms that make a
// user name of it.
func (r *Replacer) addName(n string, sure bool) {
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
	r.add(words, n, "", r.howSpelled(words, sure))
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
	if len(parts) == 0 {
		return
	}
	for _, w := range parts {
		if len(w) >= 2 && !r.company[w] {
			r.add([]string{w}, "", "", r.howSpelled([]string{w}, sure))
		}
	}
	how := r.howSpelled(parts, sure)
	first, last := parts[0], parts[len(parts)-1]
	// Where a first and a last name stand apart, an ordinary word is one too.
	apart := how != exactly && len(parts) > 1 && (sure || strings.Contains(n, "."))
	if wordNames[first] || r.products[first] || apart {
		r.names.given[first] = true
	}
	if apart {
		r.names.family[last] = true
	}
	switch {
	case len(parts) == 1:
		for _, w := range partsOfDense(first) {
			r.add([]string{w}, "", "", anyWay)
		}
	case how != exactly && len(parts) <= maxNameWords:
		for _, f := range shortForms(parts) {
			if len(strings.Join(f.words, "")) < 4 {
				continue
			}
			how := r.howSpelled(f.names, sure)
			if sure {
				how = min(how, closely) // gsales is Grace Sales, whatever sales is
			}
			r.add(f.words, "", "", how)
		}
	}
}

// twoKana is a name such as まい, which many words have in them: まいにち.
var twoKana = regexp.MustCompile(`^[ぁ-ゖァ-ヺー]{2}$`)

// partsOfDense are the family name and the given name that a name in a script
// without spaces can be cut into: 王小明 is also called 小明, 田中太郎 is 田中, and
// 김민준 is 민준. A name in Katakana comes from another language and is whole: マリア.
func partsOfDense(name string) []string {
	c := []rune(name)
	from, to := 0, 0 // where the family name can end and the given name start
	switch i := slices.IndexFunc(c, func(r rune) bool { return !unicode.In(r, unicode.Han, unicode.Hangul) }); {
	case i > 0 && dense(c[0]):
		from, to = i, i // 高橋みなみ
	case i >= 0 || len(c) < 3 || len(c) > 4:
		return nil
	case len(c) == 4 && !unicode.Is(unicode.Hangul, c[0]) || koreanFamilies[string(c[:2])]:
		from, to = 2, 2
	case unicode.Is(unicode.Hangul, c[0]):
		to = 1
	default:
		from, to = 2, 1 // 田中実 and 王小明
	}
	return slices.DeleteFunc([]string{string(c[:from]), string(c[to:])}, func(w string) bool { return !anywhere(w) })
}

// maxNameWords is how many words a person's name has at most. What has more is
// the name of something else.
const maxNameWords = 6

// form is a short form of a name: its pieces, and the ones that are a whole word
// of the name.
type form struct{ words, names []string }

// shortForms are the ways to make a user name of a name of several words. For
// Anne-Marie van der Berg they are annemarie, vanderberg, avanderberg,
// amvanderberg, aberg, vanderberga and some more.
func shortForms(parts []string) []form {
	first, last := parts[0], parts[len(parts)-1]
	var out []form
	whole := func(words ...string) { out = append(out, form{words, words}) }
	// short is a form with an initial at one end.
	short := func(start string, names []string, end string) {
		words := names
		if start != "" {
			words = slices.Concat([]string{start}, names)
		} else {
			words = slices.Concat(names, []string{end})
		}
		out = append(out, form{words, names})
	}
	whole(first, last)
	whole(last, first)
	if at := slices.IndexFunc(parts, func(w string) bool { return particles[w] }); at > 0 && at < len(parts)-1 {
		vd := "" // of van der
		for _, w := range parts[at : len(parts)-1] {
			vd += initial(w)
		}
		short(vd, parts[len(parts)-1:], "")
		short(initial(first)+vd, parts[len(parts)-1:], "")
	}
	initials := ""
	for i := 1; i < len(parts); i++ {
		given, family := parts[:i], parts[i:]
		initials += initial(parts[i-1])
		short(initials, family, "")
		short(initial(first), family, "")
		short(initial(parts[i-1]), parts[len(parts)-1:], "")
		short("", family, initial(first))
		short(initial(family[0]), given, "") // where the family name comes first
		for _, w := range family {
			if w[0] != 's' { // danas is Dana's
				short("", given, initial(w))
			}
			if !particles[w] {
				short(initial(first), []string{w}, "") // mgarcia for María García López
				break
			}
		}
		if len(given) > 1 {
			whole(given...)
			whole(slices.Concat(given, []string{last})...)
			whole(slices.Concat([]string{last}, given)...)
		}
		if len(family) > 1 {
			whole(family...)
			whole(slices.Concat(family, []string{first})...)
		}
	}
	return out
}

// particles stand in front of a family name and are none.
var particles = readWords("van von der den de del della di da dos das du la las le los el al bin ibn ben abu zu zum zur ter ten af av san santa st mac mc")

func initial(w string) string {
	_, size := utf8.DecodeRuneInString(w)
	return w[:size]
}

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
			r.addHost(label)
			label = host
		}
		words := wordsOf(label)
		r.add(words, label, label, r.howSpelled(words, false))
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
		r.add([]string{w}, "", "", r.howSpelled([]string{w}, false))
	}
}

// addHost keeps a machine's name with its domain.
func (r *Replacer) addHost(m string) {
	if words := wordsOf(m); len(words) > 0 {
		r.names.fixed[words[0]] = append(r.names.fixed[words[0]], fixed{text: m, machine: true})
	}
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
