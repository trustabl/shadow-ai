package pseudonym

import (
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// Report is in with stand-ins for every person, account and machine it names. It
// learns the names in it first, so what is printed after it has them replaced too.
// in itself does not change. The lists in the result are not all in order: a
// caller sorts it, as it does any report.
//
// The replaced report reads back under the same schema. Its agents still name
// their observations, whose ids are made again from what they hold now, and an
// agent whose keys name nobody keeps its id.
func (r *Replacer) Report(in *schema.Report) *schema.Report {
	if in == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.learnReport(in)
	r.bySource = map[string]map[string]bool{}
	p := &pass{r: r, observations: map[string]string{}, bySource: r.bySource}
	return p.report(in)
}

// learnReport learns every name in the report. The fields that hold one are
// read first, since they decide what is a person's name in the texts.
func (r *Replacer) learnReport(in *schema.Report) {
	r.learnMachine(in.Machine)
	for _, m := range in.ExpectedMachines {
		r.learnMachine(m)
	}
	for _, o := range in.Observations {
		r.learnObservation(o)
	}
	for _, a := range in.Agents {
		for _, d := range a.Devices {
			r.learnMachine(d)
		}
		if a.Owner != nil {
			r.learnAccount(a.Owner.Account)
		}
		for _, k := range slices.Concat(a.Keys, a.Fingerprints, []string{a.PrimaryKey}) {
			r.learnKey(k, false)
		}
	}
	for _, s := range in.Setups {
		r.learnRepo(s.Repo)
	}
	r.learnChanges(in.Changes)
	var texts []string
	mapStrings(reflect.ValueOf(*in), "", func(_, s string) string {
		for _, a := range anyAddress.FindAllString(s, -1) {
			r.learnAddress(strings.Replace(a, "%40", "@", 1))
		}
		for _, m := range seenMachine.FindAllStringSubmatchIndex(s, -1) {
			if m[2] < 0 && inFileName(s, m[0], m[1]) {
				continue
			}
			if m[2] >= 0 { // kevins-macbook, and not kubernetes-desktop
				if w := strings.ToLower(s[m[2]:m[3]]); r.notAPerson(w) || r.notAPerson(w+"s") {
					continue
				}
			}
			r.learnMachine(s[m[0]:m[1]])
		}
		if strings.ContainsAny(s, "'’") {
			texts = append(texts, s)
		}
		return s
	})
	r.rebuild()
	for _, s := range texts {
		r.learnSaid(s)
	}
	if len(r.said) > 0 {
		r.rebuild()
	}
}

// seenMachine is the name of somebody's machine inside a text or a host, with
// the word that may be their name: kevins-macbook-pro, or anything that ends as a
// name does on a home network.
var seenMachine = regexp.MustCompile(`(?i)\b([a-z]{3,}?)-?s-(?:macbook|mbp|mba|imac|mac|air|pc|iphone|ipad|desktop|workstation|notebook|lap[a-z]{3}|thinkpad|surface|xps)(?:-(?:air|pro|mini|max|se|[0-9]{1,4}))*(?:\.(?:local|lan|home\.arpa|home|localdomain))?\b|\b[a-z0-9][a-z0-9-]*\.(?:local|lan|home\.arpa|localdomain)\b`)

// inFileName reports whether a piece of s that looks like a machine's name is a
// part of a file's: settings.local.json, .env.local.
func inFileName(s string, from, to int) bool {
	rest := s[to:]
	if len(rest) > 1 && rest[0] == '.' && wordRune(rune(rest[1])) {
		return true
	}
	return from > 0 && s[from-1] == '.' && (from == 1 || strings.IndexByte("/\\ \"'`", s[from-2]) >= 0)
}

func (r *Replacer) learnObservation(o schema.Observation) {
	r.learnMachine(schema.MachineOf(o.Source))
	_, tenant, _ := strings.Cut(o.Source, ":")
	switch {
	case strings.HasPrefix(o.Source, "repo:"):
		r.learnRepo(tenant)
	case strings.HasPrefix(o.Source, "idp:"), strings.HasPrefix(o.Source, "saas:"):
		label, _, _ := strings.Cut(tenant, ".")
		r.places[squeeze(label)] = true
	}
	for _, field := range []string{"publisher", "provider"} {
		if s, _ := o.Evidence[field].(string); s != "" {
			first, _, _ := strings.Cut(s, " ")
			r.places[squeeze(first)] = true
			r.places[squeeze(s)] = true
		}
	}
	if s, _ := o.Evidence["source"].(string); s != "" {
		r.learnRepo(s)
	}
	person := false
	if o.Kind == schema.KindDevice {
		s, _ := o.Attributes["device"].(string)
		r.learnMachine(s)
	}
	if o.Kind == schema.KindPrincipal {
		person = o.Attributes["principal_type"] == "person"
		if id, _ := o.Attributes["principal_id"].(string); id != "" {
			_, tail := splitPersonID(id)
			switch {
			case tail != "":
				r.learnID(tail)
			case person:
				r.learnID(id)
			}
		}
	}
	for _, k := range o.Keys {
		r.learnKey(k, person)
	}
	r.learnKey(o.Fingerprint, person)
	if id, _ := o.Evidence["record_id"].(string); id != "" && (person || o.Kind == schema.KindDevice) {
		r.learnID(id)
	}
}

// learnRepo keeps who has a repo: Acme's bot is the company's.
func (r *Replacer) learnRepo(repo string) {
	if parts := strings.Split(repo, "/"); len(parts) > 1 {
		r.places[squeeze(parts[1])] = true
	}
}

// learnKey learns what a key names. person says that it is a key of a person.
func (r *Replacer) learnKey(k string, person bool) {
	form, ok := schema.ParseKey(k)
	if !ok {
		return
	}
	_, value, _ := strings.Cut(k, ":")
	switch form {
	case schema.KeyDeviceName:
		r.learnMachine(value)
	case schema.KeyDeviceSerial, schema.KeyDeviceUUID:
		r.learnHash(value)
	case schema.KeyDeviceMDM:
		_, id, _ := strings.Cut(value, ":")
		r.learnID(id)
	case schema.KeyEntraObject:
		if person {
			r.learnID(value)
		}
	case schema.KeyRepo, schema.KeyRepoCandidate:
		repo, _, _ := strings.Cut(value, ":")
		r.learnRepo(repo)
	case schema.KeyPlatform, schema.KeyResource:
		provider, id, _ := strings.Cut(value, ":")
		if _, tail := splitVendorID(provider, id); tail != "" {
			r.learnID(tail)
		} else if head, ok := chromeProfile(provider, id); ok {
			r.learnID(head)
		}
	case schema.KeyARN:
		if m := arnPerson.FindStringSubmatchIndex(k); m != nil {
			r.learnAccount(k[m[2]:m[3]])
		}
	}
}

// learnID learns the id a vendor gave a person or a machine. A short one is only
// a number and is replaced in the fields that hold one, and not in a text.
func (r *Replacer) learnID(id string) {
	switch {
	case wholeAddress.MatchString(id):
		r.learnAddress(id)
	case guid.MatchString(id):
		r.ids[strings.ToLower(id)] = kindID
	case len(id) >= 8 && !standIn.MatchString(id):
		r.ids[id] = kindID
	}
}

// personID is where the id of a person or a machine starts in the id of
// something that belongs to them: app/claude/person/32.
var personID = regexp.MustCompile(`(?:^|/)(?:user|users|person|people|member|members|device|devices|host|hosts|machine|machines)/`)

func splitPersonID(id string) (head, tail string) {
	if m := personID.FindStringIndex(id); m != nil {
		return id[:m[1]], id[m[1]:]
	}
	return id, ""
}

func splitVendorID(provider, id string) (head, tail string) {
	if provider == "chrome-enterprise" {
		return id, ""
	}
	return splitPersonID(id)
}

// chromeProfile is the user or the browser profile that a browser extension's id
// starts with.
func chromeProfile(provider, id string) (string, bool) {
	if provider != "chrome-enterprise" {
		return "", false
	}
	head, _, ok := strings.Cut(id, "/")
	return head, ok
}

// arnPerson is the part of an AWS name that is a person's: an IAM user, or the
// name of a session, which is an address when the person signed in on their own.
var arnPerson = regexp.MustCompile(`^arn:aws[a-z-]*:(?:iam|sts):[^:]*:[^:]*:(?:user/(?:[^/]+/)*|federated-user/|assumed-role/[^/]+/)([^/]+)$`)

// about is what is known about an agent or an observation besides its texts.
type about struct {
	// own is the ordinary words that are a name in it.
	own map[string]bool
	// named says that somebody at the company named it: an agent in a repo or on
	// a platform, and not a program that a vendor named.
	named bool
	// traced says that a source of traces saw it (traceSources).
	traced bool
}

// pass writes one report.
type pass struct {
	r *Replacer
	// about is what is being written, and obs the observation, as it was.
	about
	obs schema.Observation
	// ids are the ids of the observations as they were. observations is each of
	// them and what it is now.
	ids          []string
	observations map[string]string
	// aboutObs and aboutAgent go with the report's observations and agents, and
	// bySource is the names in what a repo or a machine holds.
	aboutObs, aboutAgent []about
	bySource             map[string]map[string]bool
}

func (p *pass) report(in *schema.Report) *schema.Report {
	for _, o := range in.Observations {
		p.ids = append(p.ids, o.ContentSHA256())
	}
	p.learnAbout(in)
	p.madeIDs(in)
	head := *in
	head.Observations, head.Agents, head.Setups, head.Changes = nil, nil, nil, nil
	out := mapStrings(reflect.ValueOf(head), "", p.field).Interface().(schema.Report)
	if out.Run != nil {
		out.Run.Pseudonymized = true
	}
	if in.Observations != nil {
		out.Observations = make([]schema.Observation, len(in.Observations))
	}
	for i, o := range in.Observations {
		p.about = p.aboutObs[i]
		now := p.observation(o)
		p.observations[p.ids[i]] = now.ContentSHA256()
		out.Observations[i] = now
	}
	if in.Agents != nil {
		out.Agents = make([]schema.Agent, len(in.Agents))
	}
	for i, a := range in.Agents {
		p.about = p.aboutAgent[i]
		out.Agents[i] = p.agent(a)
	}
	if in.Setups != nil {
		out.Setups = make([]schema.Setup, len(in.Setups))
	}
	for i, s := range in.Setups {
		p.about = about{own: p.bySource["repo:"+s.Repo], named: true}
		out.Setups[i] = mapStrings(reflect.ValueOf(s), "", p.field).Interface().(schema.Setup)
	}
	p.about = about{}
	out.Changes = p.changes(in)
	return &out
}

// observation is one observation of the report. The lists in it are put in
// order here, since its id is made from its bytes.
func (p *pass) observation(o schema.Observation) schema.Observation {
	p.obs = o
	o.Evidence, o.Attributes = nil, nil
	out := mapStrings(reflect.ValueOf(o), "", p.field).Interface().(schema.Observation)
	out.Keys = inOrder(out.Keys)
	if p.obs.Evidence != nil {
		out.Evidence = p.values(p.obs.Evidence, "evidence.")
	}
	if p.obs.Attributes != nil {
		out.Attributes = p.values(p.obs.Attributes, "attributes.")
	}
	p.obs = schema.Observation{}
	return out
}

// values writes the evidence or the attributes of an observation.
func (p *pass) values(in map[string]any, prefix string) map[string]any {
	out := make(map[string]any, len(in))
	for name, v := range in {
		now := mapStrings(reflect.ValueOf(&v).Elem(), prefix+name, p.field).Interface()
		if list, ok := now.([]string); ok {
			now = inOrder(list)
		}
		out[name] = now
	}
	return out
}

func inOrder(list []string) []string {
	slices.Sort(list)
	return slices.Compact(list)
}

func (p *pass) agent(a schema.Agent) schema.Agent {
	out := mapStrings(reflect.ValueOf(a), "", p.field).Interface().(schema.Agent)
	for i, t := range out.Touches {
		if t != a.Touches[i] && !schema.KeepTouch(t.Kind, t.Value) {
			out.Touches[i].Value = p.r.key.whole(a.Touches[i].Value)
		}
	}
	if key, ok := schema.PrimaryKey(out.Keys); ok {
		out.PrimaryKey = key
	}
	for _, list := range []*[]string{&out.Aliases, &out.Keys, &out.Fingerprints, &out.Devices, &out.NotChecked, &out.Sources, &out.Observations} {
		*list = inOrder(*list)
	}
	return out
}

// madeIDs decides what the ids that this tool makes turn into. An id made from
// what the report still holds stays, or is made again from what it holds now. Any
// other could be a hash of a name, which somebody can find by trying names, so it
// gets a stand-in.
func (p *pass) madeIDs(in *schema.Report) {
	made := p.r.made
	for _, a := range in.Agents {
		for _, k := range a.Keys {
			if form, _ := schema.ParseKey(k); form == schema.KeySig {
				id := k[strings.LastIndex(k, "@")+1:]
				made[id] = p.r.key.deviceID(id)
			}
		}
	}
	p.symbols(in)
	// The agents in the order of their ids, so that two that would get the same
	// id share it out the same way in every run.
	agents := slices.Clone(in.Agents)
	slices.SortFunc(agents, func(a, b schema.Agent) int { return strings.Compare(a.ID, b.ID) })
	taken := map[string]string{}
	for _, a := range agents {
		from := map[string]string{}
		for _, k := range a.Keys {
			from[schema.AgentID(k)] = schema.AgentID(p.agentKey(k))
		}
		for _, id := range slices.Concat([]string{a.ID}, a.Aliases) {
			now, ok := from[id]
			if other, used := taken[now]; !ok || used && other != id {
				now = p.r.key.agentID(id)
			}
			taken[now] = id
			made[id] = now
		}
	}
}

// symbols decides which ids of agents in code stay. The id is a hash of the
// agent's place and of the name its code gives it, so it stays when that name is
// in the report and names nobody.
func (p *pass) symbols(in *schema.Report) {
	clean := map[string]bool{}
	look := func(key, name string, d reading) {
		_, rest, _ := strings.Cut(key, ":")
		_, rest, _ = strings.Cut(rest, ":")
		file, symbol, ok := strings.Cut(rest, "#")
		if !strings.HasPrefix(key, "repo:") || !ok {
			return
		}
		id := madeID.FindString(symbol)
		if id == "" {
			return
		}
		stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
		ok = name != "" && name != stem && name != symbol && p.r.sweep(name, d) == name && p.r.sweep(file, reading{}) == file
		if was, seen := clean[id]; seen {
			ok = ok && was
		}
		clean[id] = ok
	}
	for i, o := range in.Observations {
		for _, k := range slices.Concat(o.Keys, []string{o.Fingerprint}) {
			look(k, o.Name, p.nameReading(o.Name, p.aboutObs[i]))
		}
	}
	unseen := func(k string) {
		if id := madeID.FindString(k); strings.HasPrefix(id, "agt_") {
			if _, seen := clean[id]; !seen {
				clean[id] = false
			}
		}
	}
	for _, a := range in.Agents {
		for _, k := range slices.Concat(a.Keys, a.Fingerprints) {
			unseen(k)
		}
	}
	for id, ok := range clean {
		if !ok {
			p.r.made[id] = p.r.key.symbol(id)
		}
	}
}

// vendorNamed are the kinds of evidence of a program that a vendor named.
var vendorNamed = readWords("process installed_app npm_package python_package ide_extension browser_extension network_connection oauth_grant")

// learnAbout finds what is known about every observation and agent. What one
// source says about a person counts for the whole repo, machine and agent: an
// agent that belongs to grant@corp.test on one platform is Grant's in the repo too.
func (p *pass) learnAbout(in *schema.Report) {
	at := map[string]int{}
	for i, o := range in.Observations {
		kind, _ := o.Evidence["kind"].(string)
		platform, _ := o.Evidence["platform"].(string)
		own := p.given(o)
		p.aboutObs = append(p.aboutObs, about{own: own, named: !vendorNamed[kind], traced: traceSources[platform]})
		at[p.ids[i]] = i
		if strings.HasPrefix(o.Source, "repo:") || strings.HasPrefix(o.Source, "device:") {
			join(p.bySource, o.Source, own)
		}
	}
	for i, o := range in.Observations {
		maps.Copy(p.aboutObs[i].own, p.bySource[o.Source])
	}
	for _, a := range in.Agents {
		all := about{own: p.givenAgent(a)}
		for _, id := range a.Observations {
			if i, ok := at[id]; ok {
				maps.Copy(all.own, p.aboutObs[i].own)
				all.named = all.named || p.aboutObs[i].named
				all.traced = all.traced || p.aboutObs[i].traced
			}
		}
		for _, id := range a.Observations {
			if i, ok := at[id]; ok {
				maps.Copy(p.aboutObs[i].own, all.own)
			}
		}
		p.aboutAgent = append(p.aboutAgent, all)
	}
}

// join adds words to the set called name.
func join(sets map[string]map[string]bool, name string, words map[string]bool) {
	if len(words) == 0 {
		return
	}
	if sets[name] == nil {
		sets[name] = map[string]bool{}
	}
	maps.Copy(sets[name], words)
}

// given is the ordinary words that are the names of the people an observation is
// tied to.
func (p *pass) given(o schema.Observation) map[string]bool {
	out := map[string]bool{}
	people := []string{o.Person}
	for _, field := range []string{"address", "owner", "person"} {
		s, _ := o.Attributes[field].(string)
		people = append(people, s)
	}
	for _, person := range people {
		p.r.givenOf(person, out)
	}
	return out
}

func (r *Replacer) givenOf(person string, out map[string]bool) {
	local, _, _ := strings.Cut(person, "@")
	if words := wordsOf(local); len(words) > 0 && r.names.given[words[0]] {
		out[words[0]] = true
	}
}

// givenAgent is the same for the owner of an agent and for the person whose
// grants it has.
func (p *pass) givenAgent(a schema.Agent) map[string]bool {
	out := map[string]bool{}
	if a.Owner != nil {
		p.r.givenOf(a.Owner.Person, out)
		p.r.givenOf(bareAccount(a.Owner.Account), out)
	}
	for _, k := range a.Keys {
		if fp, ok := schema.ParseFingerprint(k); ok {
			p.r.givenOf(fp.User, out)
			maps.Copy(out, p.bySource["repo:"+fp.Repo])
		}
	}
	return out
}

// mapStrings is a copy of v with every string in it given to f, with the name of
// its field: Agent.Name. A field that is added to the report later is in it too.
func mapStrings(v reflect.Value, field string, f func(field, s string) string) reflect.Value {
	switch v.Kind() {
	case reflect.String:
		out := reflect.New(v.Type()).Elem()
		out.SetString(f(field, v.String()))
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(mapStrings(v.Elem(), field, f))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(mapStrings(v.Elem(), field, f))
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(mapStrings(v.Index(i), field, f))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), mapStrings(it.Value(), field+"."+it.Key().String(), f))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		for i := range v.NumField() {
			out.Field(i).Set(mapStrings(v.Field(i), v.Type().Name()+"."+v.Type().Field(i).Name, f))
		}
		return out
	}
	return v
}
