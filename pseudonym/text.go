package pseudonym

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// edit is a piece of a text and what goes in its place. A piece that is decided
// and stays as it is has keep.
type edit struct {
	from, to int
	with     string
	keep     bool
}

// edits are the pieces of one text. None overlaps another.
type edits []edit

// free reports whether nothing is decided about a piece yet.
func (e edits) free(from, to int) bool {
	return !slices.ContainsFunc(e, func(x edit) bool { return x.from < to && from < x.to })
}

func (e *edits) put(from, to int, with string) {
	if from < to && e.free(from, to) {
		*e = append(*e, edit{from: from, to: to, with: with})
	}
}

func (e *edits) keep(from, to int) {
	if from < to && e.free(from, to) {
		*e = append(*e, edit{from: from, to: to, keep: true})
	}
}

// apply writes s with its pieces replaced. A stand-in that would touch a letter
// or a digit gets a dash, so it reads as a word of its own and is one the next
// time.
func (e edits) apply(s string) string {
	if !slices.ContainsFunc(e, func(x edit) bool { return !x.keep }) {
		return s
	}
	slices.SortFunc(e, func(a, b edit) int { return cmp.Compare(a.from, b.from) })
	var b strings.Builder
	at := 0
	glued := false // the text ends with a stand-in
	write := func(piece string, standIn bool) {
		if piece == "" {
			return
		}
		first, _ := utf8.DecodeRuneInString(piece)
		if standIn || glued {
			last, _ := utf8.DecodeLastRuneInString(b.String())
			if b.Len() > 0 && wordRune(last) && wordRune(first) {
				b.WriteByte('-')
			}
		}
		b.WriteString(piece)
		glued = standIn
	}
	for _, x := range e {
		write(s[at:x.from], false)
		if x.keep {
			write(s[x.from:x.to], false)
		} else {
			write(x.with, true)
		}
		at = x.to
	}
	write(s[at:], false)
	return b.String()
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// alone reports whether a piece of s has no letter or digit on either side. One of
// a dense script beside one of another counts as none.
func alone(s string, from, to int) bool {
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	first, _ := utf8.DecodeRuneInString(s[from:])
	last, _ := utf8.DecodeLastRuneInString(s[:to])
	after, _ := utf8.DecodeRuneInString(s[to:])
	return (from == 0 || !wordRune(before) || dense(before) != dense(first)) &&
		(to == len(s) || !wordRune(after) || dense(after) != dense(last))
}

// reading is what is known about a text besides its letters.
type reading struct {
	// own is the ordinary words that are a name in the record the text belongs
	// to: on what belongs to grant@corp.test, Grant is a person.
	own map[string]bool
	// named says that people choose this text, so in own a product's name is a
	// person's too.
	named bool
	// tool says that the text is this tool's own, printed beside the report.
	tool bool
}

// person reports whether an ordinary word is a person's name here.
func (d reading) person(r *Replacer, s string, toks []token, i int) bool {
	w := toks[i].fold
	product := r.products[w]
	if d.own[w] && (d.named || !product) && !inSentence(s, toks, i) {
		return true
	}
	known := r.names.given[w] || r.names.family[w] && toks[i].capital
	return known && (!d.tool || !product) && possessive(s, toks, i)
}

// grammar are the names that are mostly something else in the middle of a
// sentence. forPerson are the words that a person does follow there.
var (
	grammar = readWords("an are back can di do down else even ever go just la like may mean means mine more my nor of per said saw say se see so " +
		"than to true wake well will you")
	forPerson = readWords("and ask by for from hey hi or with")
)

// inSentence reports whether a word is itself and no name: the agent that will
// page. In "will helper" and "ask will first" it is a name.
func inSentence(s string, toks []token, i int) bool {
	return grammar[toks[i].fold] && !toks[i].capital && i > 0 && i+1 < len(toks) && !forPerson[toks[i-1].fold] &&
		s[toks[i-1].to:toks[i].from] == " " && s[toks[i].to:toks[i+1].from] == " "
}

// sweep is s with every name in it replaced. A changed text is read again: what
// stood beside a name is now a word of its own, and can be one too.
func (r *Replacer) sweep(s string, d reading) string {
	for range 5 {
		now := r.sweepOnce(s, d)
		if now == s {
			break
		}
		s = now
	}
	return s
}

func (r *Replacer) sweepOnce(s string, d reading) string {
	if len(s) < 2 {
		return s
	}
	var e edits
	r.shapes(s, &e)
	toks := split(s)
	for i := range toks {
		toks[i].taken = !e.free(toks[i].from, toks[i].to)
	}
	for i := 0; i < len(toks); {
		if toks[i].taken {
			i++
			continue
		}
		i = r.nameAt(s, toks, i, d, &e)
	}
	return e.apply(s)
}

var (
	// anyAddress is an address inside a text. The @ may be written %40, and a
	// guest's in Entra has #EXT# before it.
	anyAddress = regexp.MustCompile(`(?i)[a-z0-9][a-z0-9._%+'-]*(?:#ext#)?(?:@|%40)[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.[a-z](?:[a-z0-9-]*[a-z0-9])?`)
	// wholeAddress is a text that is one address.
	wholeAddress = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._%+'-]*@[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)
	// aVersion starts what follows the @ of package@1.2.3.
	aVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.`)
	// madeID is an id this tool makes from a name or a key.
	madeID = regexp.MustCompile(`(?:dsc|dev)_[0-9a-f]{16}|agt_[0-9a-f]{8}`)
	// longHex is a GUID or a hash.
	longHex = regexp.MustCompile(`[0-9a-fA-F]{8}-(?:[0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}|[0-9a-fA-F]{16,}`)
	// idWord is a text that a vendor's id could be, or a part of one, and idPart
	// a piece of it with no dash.
	idWord = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_-]{3,}[A-Za-z0-9]`)
	idPart = regexp.MustCompile(`[A-Za-z0-9]{5,}`)
	// homeFolder ends where the name of a person's home folder starts. The path
	// is a whole one: app/users/agent.py is a file in a repo. A person's files
	// in OneDrive are in a folder of theirs too.
	homeFolder = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.~-])(?:[a-z]:)?[\\/]+(?:(?:mnt|var|private|export|host|hostfs|rootfs|system[\\/]+volumes[\\/]+data|[a-z])[\\/]+)*(?:users|home|documents and settings)[\\/]+` +
		`|-my\.sharepoint\.[a-z]+/(?::[a-z]:/[a-z]/)?personal/`)
)

// sharedHomes are the folders beside the home folders that are nobody's.
var sharedHomes = map[string]bool{"shared": true, "public": true, "default": true, "default user": true, "all users": true, "linuxbrew": true}

// shapes decides the pieces of s that their form gives away: addresses, home
// folders, ids and hashes. It also keeps the stand-ins, so a text that has been
// swept is the same after another sweep.
func (r *Replacer) shapes(s string, e *edits) {
	if strings.Contains(s, "-") {
		for _, m := range standIn.FindAllStringIndex(s, -1) {
			if alone(s, m[0], m[1]) {
				e.keep(m[0], m[1])
			}
		}
	}
	if strings.Contains(s, "@") || strings.Contains(s, "%40") {
		for _, m := range anyAddress.FindAllStringIndex(s, -1) {
			if a := addressIn(s[m[0]:m[1]]); a != "" {
				e.put(m[0], m[1], r.key.address(a))
			}
		}
	}
	if strings.Contains(s, "_") {
		for _, m := range madeID.FindAllStringIndex(s, -1) {
			if !alone(s, m[0], m[1]) {
				continue
			}
			if id, ok := r.made[s[m[0]:m[1]]]; ok {
				e.put(m[0], m[1], id)
			} else {
				e.keep(m[0], m[1])
			}
		}
	}
	if len(s) >= 5 && len(r.ids)+len(r.serials)+len(r.hashed) > 0 {
		for _, m := range idWord.FindAllStringIndex(s, -1) {
			if id, ok := r.idIn(s[m[0]:m[1]]); ok {
				e.put(m[0], m[1], id)
				continue
			}
			for _, part := range idPart.FindAllStringIndex(s[m[0]:m[1]], -1) { // agent-C02ABC123DEF
				if id, ok := r.idIn(s[m[0]+part[0] : m[0]+part[1]]); ok {
					e.put(m[0]+part[0], m[0]+part[1], id)
				}
			}
		}
	}
	if len(s) >= 16 {
		for _, m := range longHex.FindAllStringIndex(s, -1) {
			if !alone(s, m[0], m[1]) {
				continue
			}
			whole := strings.ToLower(s[m[0]:m[1]])
			if id, ok := r.idStandIn(whole); ok {
				e.put(m[0], m[1], id)
			} else if r.knowsHash(whole) {
				e.put(m[0], m[1], r.key.id(whole))
			} else {
				e.keep(m[0], m[1])
			}
		}
	}
	if strings.ContainsAny(s, `/\`) {
		for _, home := range r.homes {
			for _, m := range home.FindAllStringIndex(s, -1) {
				if endsFolder(s[m[1]:]) && (m[0] == 0 || !wordRune(rune(s[m[0]-1]))) {
					e.put(m[0], m[1], "~")
				}
			}
		}
		for at := 0; ; {
			m := homeFolder.FindStringIndex(s[at:])
			if m == nil {
				break
			}
			from := at + m[1]
			to := from + r.folderName(s[from:])
			if name := s[from:to]; !sharedHomes[strings.ToLower(name)] {
				e.put(from, to, r.key.name(name))
			}
			at = max(to, from)
			if at >= len(s) {
				break
			}
		}
	}
}

// addressIn is the address in a piece that looks like one, or "" when it is
// something else: git@github.com is how git signs in, package@1.2.3 a version and
// logo@2x.png a picture.
// Entra writes dana@partner.test as dana_partner.test#EXT#@corp.test when Dana is
// a guest.
func addressIn(s string) string {
	a := strings.ToLower(s)
	if strings.Contains(a, "%") {
		a = strings.ReplaceAll(strings.Replace(a, "%40", "@", 1), "%23", "#")
	}
	local, domain, _ := strings.Cut(a, "@")
	if guest, ok := strings.CutSuffix(local, "#ext#"); ok {
		local, a = guest, guest+"@"+domain
		if name, home, ok := cutLast(guest, "_"); ok && wholeAddress.MatchString(name+"@"+home) {
			local, domain, a = name, home, name+"@"+home
		}
	}
	if _, end, _ := cutLast(domain, "."); local == "git" || domain == Domain || aVersion.MatchString(domain) || fileEnds[end] {
		return ""
	}
	return a
}

// endsFolder reports whether a folder's name ends where rest starts.
func endsFolder(rest string) bool {
	if rest == "" || strings.ContainsRune(`/\:;,)'"`+"\n\r\t ", rune(rest[0])) {
		return true
	}
	return rest[0] == '.' && endsFolder(rest[1:])
}

// folderName is the size of the folder's name that s starts with. On Windows it
// can hold spaces, and then it counts when the path goes on after it or when it
// is an account's.
func (r *Replacer) folderName(s string) int {
	n := strings.IndexAny(s, `/\:*?"<>|`+"\r\n\t")
	if n < 0 {
		n = len(s)
	}
	name := s[:n]
	if n < len(s) && (s[n] == '/' || s[n] == '\\') && !strings.HasSuffix(name, " ") && strings.Count(name, " ") <= 3 && !strings.ContainsAny(name, ",;") {
		return n
	}
	if i := strings.IndexAny(name, " ,;)'"); i >= 0 {
		for end := i; end < len(name) && end < i+60; end++ {
			if r.accounts[strings.ToLower(name[:end+1])] && endsFolder(s[end+1:]) {
				return end + 1
			}
		}
		name = name[:i]
	}
	return len(strings.TrimRight(name, "."))
}

// nameAt decides the token i, and with it the ones after it that belong to the
// same name. It gives the token to go on with.
func (r *Replacer) nameAt(s string, toks []token, i int, d reading, e *edits) int {
	t := toks[i]
	if f, to := r.fixedAt(s, t); to > 0 && e.free(t.from, to) {
		with := r.key.name(f.text)
		if f.machine {
			with = r.key.machine(f.text)
		}
		e.put(t.from, to, with)
		for i < len(toks) && toks[i].from < to {
			i++
		}
		return i
	}
	if last, key := r.longestAt(s, toks, i); key != "" {
		to := toks[last].to
		e.put(t.from, to, r.nameStandIn(key, s[t.from:to]))
		return last + 1
	}
	if !t.letters || t.random {
		return i + 1
	}
	if d.person(r, s, toks, i) {
		e.put(t.from, t.to, r.key.name(t.fold))
		return i + 1
	}
	if len(t.fold) > maxWord {
		if r.holdsName(t.fold) {
			e.put(t.from, t.to, r.key.name(t.fold))
		}
		return i + 1
	}
	r.within(t.fold, 0, func(from, to int) {
		e.put(offset(s, t, from), offset(s, t, to), r.key.name(t.fold[from:to]))
	})
	return i + 1
}

// maxWord is the longest word that is cut at the names in it. Nobody writes a
// longer one, and to cut it takes a time that grows much faster than the word.
const maxWord = 1000

// holdsName reports whether one of the names that are looked for anywhere inside
// a word is in w.
func (r *Replacer) holdsName(w string) bool {
	for _, size := range r.names.sizes {
		for n := 0; n+size <= len(w); n++ {
			if name := w[n : n+size]; r.names.person(name) && r.names.by[name].how != onItsOwn && anywhere(name) {
				return true
			}
		}
	}
	return false
}

// within gives found every name inside a word. A script without spaces writes
// several in one.
func (r *Replacer) within(w string, at int, found func(from, to int)) {
	from, to := r.inside(w)
	if to == 0 {
		return
	}
	found(at+from, at+to)
	r.within(w[:from], at, found)
	r.within(w[to:], at+to, found)
}

// nameStandIn stands for a known name written as text.
func (r *Replacer) nameStandIn(key, text string) string {
	machines := r.names.by[key].machines
	if len(machines) == 0 {
		return r.key.name(key)
	}
	// Two machines can differ in a dash alone. The one meant is the one written.
	if m := strings.ToLower(text); slices.Contains(machines, m) {
		return r.key.machine(m)
	}
	return r.key.machine(machines[0])
}

// fixedAt finds the longest name with one spelling that starts at t, and where
// it ends.
func (r *Replacer) fixedAt(s string, t token) (found fixed, to int) {
	for _, f := range r.names.fixed[t.fold] {
		end := t.from + len(f.text)
		if len(f.text) <= to-t.from || end > len(s) || !strings.EqualFold(s[t.from:end], f.text) || !alone(s, t.from, end) {
			continue
		}
		found, to = f, end
	}
	return found, to
}

// soft are what can stand between the words of a name.
var soft = map[string]bool{"": true, " ": true, ".": true, "_": true, "-": true, "+": true, "'": true, "’": true, ", ": true, ". ": true}

// longestAt finds the longest known name that starts at token i, and its last
// token.
func (r *Replacer) longestAt(s string, toks []token, i int) (last int, found string) {
	key := ""
	for j := i; j < len(toks); j++ {
		if toks[j].taken || j > i && !soft[s[toks[j-1].to:toks[j].from]] {
			break
		}
		key += toks[j].fold
		if len(key) > r.names.longest || len(key) >= 2 && !r.names.starts[key[:2]] {
			break
		}
		if k, ok := r.names.by[key]; ok && r.fits(s, toks, i, j, k) {
			last, found = j, key
		}
	}
	return last, found
}

// fits reports whether the tokens i to j spell the name k in a way that means it.
func (r *Replacer) fits(s string, toks []token, i, j int, k known) bool {
	run := toks[i : j+1]
	if run[0].random || run[len(run)-1].random {
		// Two letters inside a random id are no name. The whole id may be one.
		return alone(s, run[0].from, run[len(run)-1].to)
	}
	if len(run) == 1 {
		return true
	}
	if k.how == onItsOwn {
		return false
	}
	joined, close, rare := true, true, false
	size := 0
	for n, t := range run {
		size += len(t.fold)
		if t.letters && len(t.fold) >= 3 && !r.ordinary(t.fold) {
			rare = true
		}
		if n == 0 {
			continue
		}
		sep := s[run[n-1].to:t.from]
		if sep != "" {
			joined = false
		}
		if sep == " " && !(run[n-1].capital && t.capital) || len(sep) > 1 || sep == "'" {
			close = false
		}
		if t.fold == "s" && n == len(run)-1 && apostrophe(sep) > 0 {
			return false // Dana's is Dana and an s
		}
	}
	if k.how == closely {
		return close
	}
	if k.words > 1 {
		return true
	}
	// A name learned in one piece can be cut anywhere: marina is "mar ina" and
	// also "in a" plus three letters more.
	initial := len(run) == 2 && len(run[0].fold) == 1 && run[0].capital && run[1].capital
	return rare && (size >= 6 || size >= 5 && joined || initial)
}

// shortNameEnds are the only words that count after a name of three letters:
// tim is not in timeline, and lee is in leebot.
var shortNameEnds = readWords("bot bots gpt ai llm agent agents assistant assistants helper helpers")

// shortNameStarts are the ones that count before it.
var shortNameStarts = readWords("ask my hey")

// inside finds a name that has something joined to it: danas, leebot, askdana,
// or a long name anywhere in the word. It gives the part of the word that is the
// name, or 0, 0.
func (r *Replacer) inside(w string) (from, to int) {
	if r.ordinary(w) || r.company[w] {
		return 0, 0
	}
	if first, _ := utf8.DecodeRuneInString(w); dense(first) {
		for _, at := range afterDense.FindAllStringIndex(w, -1) {
			if at[0] > 0 && r.names.person(w[:at[0]]) {
				return 0, at[0]
			}
		}
		for _, at := range addressed.FindAllStringIndex(w, -1) {
			for from := range w[:at[0]] { // 给建设老师发邮件
				if r.names.person(w[from:at[0]]) {
					return from, at[0]
				}
			}
		}
	}
	if one, ok := strings.CutSuffix(w, "s"); ok && len(one) >= 3 && r.names.person(one) {
		return 0, len(one)
	}
	for n := len(w) - 2; n >= 3; n-- {
		if !r.names.person(w[:n]) {
			continue
		}
		rest := w[n:]
		one, _ := strings.CutPrefix(rest, "s") // danasbot
		if n == 3 && (shortNameEnds[rest] || shortNameEnds[one]) || n > 3 && (r.glued(rest, glueEnds) || r.glued(one, glueEnds)) {
			return 0, n
		}
	}
	for n := 2; n <= len(w)-3; n++ {
		if !r.names.person(w[n:]) {
			continue
		}
		head := w[:n]
		if len(w)-n == 3 && shortNameStarts[head] || len(w)-n > 3 && r.glued(head, glueStarts) {
			return n, len(w)
		}
	}
	for _, size := range r.names.sizes {
		for n := 0; n+size <= len(w); n++ {
			if name := w[n : n+size]; r.names.person(name) && r.names.by[name].how != onItsOwn && anywhere(name) {
				return n, n + size
			}
		}
	}
	return 0, 0
}

// glued reports whether w is a word that people join to a name.
func (r *Replacer) glued(w string, short map[string]bool) bool {
	return short[w] || len(w) >= 4 && r.ordinary(w)
}

// offset is where the letter n of a token starts in the text. An accent stays
// with the letter before it.
func offset(s string, t token, n int) int {
	i := t.from
	for n > 0 && i < t.to {
		c, size := utf8.DecodeRuneInString(s[i:])
		n -= len(foldRune(c))
		i += size
	}
	for i > t.from && i < t.to {
		c, size := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsMark(c) {
			break
		}
		i += size
	}
	return i
}
