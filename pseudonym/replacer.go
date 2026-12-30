package pseudonym

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Replacer puts stand-ins in the place of names. What it has learned decides
// which names it finds; the key alone decides what a name turns into. It is safe
// for use by several goroutines at once.
type Replacer struct {
	mu  sync.Mutex
	key Key
	// products is the words of the names of products, and productNames each of
	// those names whole. Some are a person's name too: Cody, Monica, Devin.
	products, productNames map[string]bool
	// What was learned: addresses, accounts, people's own names, owners that can
	// be a team as well, names said in a text and machines, in lower case.
	addresses, accounts, people, owners, said, machines map[string]bool
	// ids are the vendors' ids of people and machines, and the kind of stand-in
	// each gets. serials are the serial numbers of machines, in capitals. Of some
	// serial numbers and hardware ids a run has only the hash.
	ids     map[string]string
	serials map[string]bool
	hashed  map[[sha256.Size]byte]bool
	// made are the ids this tool made that have changed, old to new.
	made map[string]string
	// bySource is the names in what a repo or a machine of the last report holds.
	bySource map[string]map[string]bool
	// places are the words of what a report is about: repo owners, publishers,
	// tenants. A word of one with 's is not a person.
	places map[string]bool
	// company is the words of the mail domains several people share.
	company map[string]bool
	homes   []*regexp.Regexp
	// names is what to look for, made from all that. It is stale when something
	// was learned since.
	names names
	stale bool
}

// New makes a Replacer with a key of its own, which nobody has once the run is
// over. UseKey gives it one that is kept.
func New() *Replacer {
	r := &Replacer{
		key: NewKey(), products: map[string]bool{}, productNames: map[string]bool{},
		addresses: map[string]bool{}, accounts: map[string]bool{}, people: map[string]bool{}, owners: map[string]bool{}, said: map[string]bool{}, machines: map[string]bool{},
		ids: map[string]string{}, serials: map[string]bool{}, hashed: map[[sha256.Size]byte]bool{}, made: map[string]string{}, places: map[string]bool{},
	}
	r.rebuild()
	return r
}

// ready takes the lock and brings the names up to date. The caller unlocks.
func (r *Replacer) ready() {
	r.mu.Lock()
	if r.stale {
		r.rebuild()
	}
}

// UseKey makes every stand-in with key from here on. It comes before Report.
func (r *Replacer) UseKey(key Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.key = key
}

// Keep says which names are products'. A word of one is not taken for a person's
// where a product can be meant: a mailbox called cursor@corp.test does not take
// the word Cursor out of the report.
func (r *Replacer) Keep(products ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range products {
		for _, t := range split(p) {
			if t.letters && len(t.fold) > 1 {
				r.products[t.fold] = true
			}
		}
		if whole := squeeze(p); len(whole) > 1 {
			r.products[whole], r.productNames[whole] = true, true
		}
	}
	r.stale = true
}

// Learn adds names to look for: people's addresses, account names and the names
// of machines. An empty one is left out.
func (r *Replacer) Learn(addresses, accounts, machines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range addresses {
		r.learnAddress(a)
	}
	for _, a := range accounts {
		r.learnAccount(a)
	}
	for _, m := range machines {
		r.learnMachine(m)
	}
	r.stale = true
}

// LearnHome says where a home folder of the person who runs the tool is. In a
// text it turns into ~, and the folder's name is learned as an account.
func (r *Replacer) LearnHome(path string) {
	path = string([]rune(path)) // a name on Linux can hold any bytes, and a pattern cannot
	parts := strings.FieldsFunc(path, func(c rune) bool { return c == '/' || c == '\\' })
	if len(parts) == 0 {
		return
	}
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = regexp.QuoteMeta(p)
	}
	start := ""
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
		start = `[\\/]+`
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.homes = append(r.homes, regexp.MustCompile(`(?i)`+start+strings.Join(quoted, `[\\/]+`)))
	r.learnAccount(parts[len(parts)-1])
	r.stale = true
}

func (r *Replacer) learnAddress(a string) {
	if a = addressIn(strings.TrimSpace(a)); wholeAddress.MatchString(a) {
		r.addresses[a] = true
	}
}

// bareAccount is an account's name without the domain that Windows writes in
// front of some, as in CORP\dana.
func bareAccount(a string) string {
	if i := strings.LastIndexAny(a, `\/`); i >= 0 && i+1 < len(a) {
		return a[i+1:]
	}
	return a
}

// learnAccount learns an account name. Some are an address.
func (r *Replacer) learnAccount(a string) {
	a = strings.ToLower(bareAccount(strings.TrimSpace(a)))
	if wholeAddress.MatchString(a) {
		r.learnAddress(a)
		return
	}
	if a != "" && !standIn.MatchString(a) {
		r.accounts[a] = true
	}
}

// inBrackets is what a company adds to its people's names: Dana Smith (Acme).
var inBrackets = regexp.MustCompile(`\([^()]*\)|\[[^\[\]]*\]`)

// learnPerson learns a person's own name, as a source gives it with their
// address. One in ordinary words alone is no name to look for: it can be a team's
// or an app's.
func (r *Replacer) learnPerson(n string) {
	n = strings.ToLower(n)
	for _, more := range inBrackets.FindAllString(n, -1) {
		if strings.ContainsFunc(n, dense) { // Wei Zhang (张伟)
			r.learnPerson(strings.Trim(more, "()[]"))
		}
	}
	n = strings.TrimSpace(inBrackets.ReplaceAllString(n, ""))
	if wholeAddress.MatchString(n) {
		r.learnAddress(n)
	} else if n != "" && !standIn.MatchString(n) {
		r.people[n] = true
	}
}

// learnOwner learns who has something, as a word in a tag or a field says. There
// can be several. rebuild leaves out the teams and the companies.
func (r *Replacer) learnOwner(o string) {
	o = strings.ToLower(anyAddress.ReplaceAllString(inBrackets.ReplaceAllString(o, ""), "")) // Hear has the address
	for _, part := range ownerEnds.Split(o, -1) {
		one := []string{part}
		if strings.Contains(part, ",") { // two owners, or Smith, Dana
			one = append(one, strings.Split(part, ",")...)
		}
		for _, o := range one {
			if o = strings.TrimSpace(o); o != "" && !guid.MatchString(o) && !standIn.MatchString(o) && len(wordsOf(o)) <= maxNameWords {
				r.owners[o] = true
			}
		}
	}
}

// ownerEnds is what stands between a person and their team, and between two
// owners: Dana Smith / Data Team.
var ownerEnds = regexp.MustCompile(nameEnds.String() + `|\s*;\s*|\s+(?:&|and)\s+`)

// serialNumber is one that is found in a text. Some makers write "None" or "To
// be filled by O.E.M." there. In a machine's name, inName is one: 4F7K2L1 and
// 5CD1234ABC are, and web01, oauth2proxy and ubuntu2204lts are words. Windows
// makes a name of defaultName and some letters and digits.
var (
	serialNumber = regexp.MustCompile(`^(?:[A-Z0-9]*[A-Z][A-Z0-9]*|[0-9]{8,})$`)
	inName       = regexp.MustCompile(`^[a-z]+[0-9]+[a-z]+[0-9]|^[0-9]+[a-z]+[0-9]`)
	defaultName  = regexp.MustCompile(`^(?:desktop|win|lap[a-z]{3})-([a-z0-9]{7,})$`)
)

// learnSerial learns the serial number of a machine.
func (r *Replacer) learnSerial(s string) {
	if s = strings.TrimSpace(s); r.ordinary(strings.ToLower(s)) {
		return // Unspecified
	}
	r.learnID(s)
	s = strings.ToUpper(s)
	if len(s) >= 5 && serialNumber.MatchString(s) && strings.ContainsAny(s, "0123456789") {
		r.serials[s] = true
	}
}

// learnHash learns the SHA-256 of a serial number or a hardware id.
func (r *Replacer) learnHash(sum string) {
	if raw, err := hex.DecodeString(sum); err == nil && len(raw) == sha256.Size {
		r.hashed[[sha256.Size]byte(raw)] = true
	}
}

func (r *Replacer) knowsHash(v string) bool {
	return len(r.hashed) > 0 && r.hashed[sha256.Sum256([]byte(v))]
}

// idIn stands for the id or the serial number that a piece of a text is.
func (r *Replacer) idIn(s string) (string, bool) {
	serial, small := strings.ToUpper(s), strings.ToLower(s)
	// A word of small letters alone is no serial number.
	if r.serials[serial] || s != small && r.knowsHash(serial) || strings.ContainsAny(s, "0123456789") && r.knowsHash(serial) {
		return r.key.id(serial), true
	}
	if id, ok := r.idStandIn(s); ok {
		return id, true
	}
	return r.idStandIn(small) // an account that is an id was learned in lower case
}

// idStandIn stands for the id of a person or a machine that r knows.
func (r *Replacer) idStandIn(id string) (string, bool) {
	switch r.ids[id] {
	case kindID:
		return r.key.id(id), true
	case kindName:
		return r.key.name(id), true
	}
	return "", false
}

func (r *Replacer) learnMachine(m string) {
	m = strings.ToLower(strings.TrimSpace(m))
	if m == "" || standIn.MatchString(m) {
		return
	}
	r.machines[m] = true
	if made := defaultName.FindStringSubmatch(m); made != nil {
		r.learnSerial(made[1])
		return
	}
	for _, part := range idPart.FindAllString(m, -1) { // nyc-5cd1234abc
		if len(part) >= 7 && inName.MatchString(part) && !slices.ContainsFunc(wordsOf(part), func(w string) bool { return len(w) >= 4 && r.ordinary(w) }) {
			r.learnSerial(part)
		}
	}
}

// Text is s with stand-ins for the names r knows. It is for what is printed
// beside the report: the tool's own sentences stay as they are.
func (r *Replacer) Text(s string) string {
	r.ready()
	defer r.mu.Unlock()
	return r.sweep(s, reading{tool: true})
}

// NamedBy is a name that one of people gave something, such as an MCP server on their
// machine, with stand-ins. An ordinary word that is the first name of one of them is a
// person's there, as in the report: grant-crm on Grant's machine.
func (r *Replacer) NamedBy(people []string, s string) string {
	r.ready()
	defer r.mu.Unlock()
	own := map[string]bool{}
	for _, p := range people {
		r.givenOf(bareAccount(p), own)
	}
	return r.sweep(s, reading{own: own})
}

// InRepo is a name that somebody gave something in a repo, such as an MCP server in its
// settings files, with stand-ins. It is read as the replaced report reads one there, so it
// comes after that.
func (r *Replacer) InRepo(repo, s string) string {
	r.ready()
	defer r.mu.Unlock()
	return r.sweep(s, reading{own: r.bySource["repo:"+repo]})
}

// Repo is the name that the replaced report gives a repo, host/owner/name.
func (r *Replacer) Repo(s string) string {
	r.ready()
	defer r.mu.Unlock()
	return r.repo(s)
}

// Person is the stand-in for a person as the report writes one: an address, or
// the name of an account.
func (r *Replacer) Person(p string) string {
	r.ready()
	defer r.mu.Unlock()
	if p == "" {
		return ""
	}
	return r.person(p)
}

// Machine is the stand-in for a machine's name.
func (r *Replacer) Machine(m string) string {
	r.ready()
	defer r.mu.Unlock()
	if m == "" {
		return ""
	}
	return r.key.machine(m)
}

// ID is the id that the replaced report gives the agent or machine that had id
// before.
func (r *Replacer) ID(id string) string {
	r.ready()
	defer r.mu.Unlock()
	if now, ok := r.made[id]; ok {
		return now
	}
	return id
}

// Writer passes on to w what is written to it, with stand-ins for the names r
// knows by then. Each Write is taken on its own, so a prompt shows at once.
func (r *Replacer) Writer(w io.Writer) io.Writer { return writer{r, w} }

type writer struct {
	r *Replacer
	w io.Writer
}

func (w writer) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.w, w.r.Text(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
