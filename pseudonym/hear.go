package pseudonym

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/trustabl/shadow-ai/schema"
)

// Hear learns the people and the machines that an answer of a source names. The
// report holds only those that an agent is tied to, and an agent can be called
// after any of them; a source also says that dsmith@corp.test is Dana Smith.
// Their names are kept, and nothing else of the answer.
func (r *Replacer) Hear(body []byte) {
	var h heard
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var err error
	for err == nil { // one value, or one on each line
		err = h.value(dec, "", 0)
	}
	if err != io.EOF { // it is no JSON, or only a part of it
		for _, a := range anyAddress.FindAll(body, -1) {
			h.addresses = append(h.addresses, string(a))
		}
	}
	if h.empty() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range h.addresses {
		r.learnAddress(a)
	}
	for _, a := range h.accounts {
		r.learnAccount(a)
	}
	for _, p := range h.people {
		r.learnPerson(p)
	}
	for _, o := range h.owners {
		r.learnOwner(o)
	}
	for _, m := range h.machines {
		r.learnMachine(m)
	}
	for _, serial := range h.serials {
		r.learnSerial(serial)
	}
	r.stale = true
}

// LearnFrom learns the names in what the sources gave, also in what the report
// leaves out.
func (r *Replacer) LearnFrom(list []schema.Observation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range list {
		r.learnObservation(o)
		for _, p := range []string{o.Person, text(o.Attributes, "address"), text(o.Attributes, "owner"), text(o.Attributes, "person")} {
			r.learnAccount(p)
		}
	}
	r.stale = true
}

func text(fields map[string]any, name string) string {
	s, _ := fields[name].(string)
	return s
}

// heard is what one answer names. owners can be people, and teams too.
type heard struct {
	addresses, accounts, people, owners, machines, serials []string
}

func (h *heard) empty() bool {
	return len(h.addresses)+len(h.accounts)+len(h.people)+len(h.owners)+len(h.machines)+len(h.serials) == 0
}

// namedAddress is an address with whose it is in front: Dana Smith <dana@corp.test>.
var namedAddress = regexp.MustCompile(`^\s*["']?([^<>@"]{2,100}?)["']?\s*<([^<>\s]+@[^<>\s]+)>\s*$`)

// text takes the addresses out of a text of an answer.
func (h *heard) text(s string) {
	if !strings.Contains(s, "@") && !strings.Contains(s, "%40") {
		return
	}
	h.addresses = append(h.addresses, anyAddress.FindAllString(s, -1)...)
	if m := namedAddress.FindStringSubmatch(s); m != nil && !ofCompany(m[1], m[2]) {
		h.people = append(h.people, m[1])
	}
}

// companyMailbox are the mailboxes of a company that nobody has at a domain of
// their own, as they have me@, hello@ and mail@.
var companyMailbox = readWords("eng engineering support help helpdesk noreply billing sales security ops devops team platform opensource oss build ci release releases")

// ofCompany reports whether a name is that of the company whose mailbox it has,
// alone or with a team's: Acme or Acme Support, for support@acme.test. A name
// that a person could have is theirs: Dana Smith, for help@danasmith.test.
func ofCompany(name, address string) bool {
	local, domain, _ := strings.Cut(strings.ToLower(address), "@")
	if !companyMailbox[squeeze(local)] {
		return false
	}
	_, own, ok := cutLast(ownDomain(domain), ".")
	if !ok {
		own = ownDomain(domain)
	}
	words := slices.DeleteFunc(wordsOf(name), func(w string) bool { return teamWords[w] || programWords[w] })
	return strings.Join(words, "") == squeeze(own) &&
		(len(words) == 1 || !slices.ContainsFunc(words, func(w string) bool { return wordNames[w] || !ordinaryWords[w] }))
}

// maxDepth is how deep an answer is read. None is as deep as that.
const maxDepth = 100

var errTooDeep = errors.New("the answer is too deep")

// value reads one JSON value. A piece at a time, an answer of any size takes
// little memory.
func (h *heard) value(dec *json.Decoder, key string, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	return h.rest(dec, tok, key, depth)
}

func (h *heard) rest(dec *json.Decoder, tok json.Token, key string, depth int) error {
	if depth > maxDepth {
		return errTooDeep
	}
	if s, ok := tok.(string); ok {
		h.text(s)
		return nil
	}
	switch tok {
	case json.Delim('['):
		for dec.More() {
			if err := h.value(dec, key, depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case json.Delim('{'):
		o := record{key: key}
		for dec.More() {
			name, err := dec.Token()
			if err != nil {
				return err
			}
			field, _ := name.(string)
			h.text(field) // some answers are a table by address
			field = plain(field)
			v, err := dec.Token()
			if err != nil {
				return err
			}
			switch v := v.(type) {
			case string:
				h.text(v)
				o.field(field, strings.TrimSpace(v))
			case bool:
				o.program = o.program || v && field == "isbot"
			default:
				if field == "value" && o.tag != "" {
					field = o.tag // {"key": "user.name", "value": {"stringValue": "dana"}}, as traces have it
				}
				if err := h.rest(dec, v, field, depth+1); err != nil {
					return err
				}
			}
		}
		o.tell(h)
		_, err := dec.Token()
		return err
	}
	return nil
}

// plain writes user_name, userName, user.name, corp.test/user-name and
// corp:UserName as one. What app.kubernetes.io/name holds is an app's name.
func plain(field string) string {
	field = plainKey.Replace(strings.ToLower(field))
	if i := strings.LastIndexAny(field, "/:"); field[i+1:] != "name" {
		field = field[i+1:]
	}
	return field
}

var plainKey = strings.NewReplacer("_", "", "-", "", ".", "")

// record is what one JSON object says of who or what it is about.
type record struct {
	key string // the name of the field that holds it
	// address is its own mail address, and logins are the names of its account.
	address string
	logins  []string
	// first and last are the two parts of a person's name, people the whole of
	// it and name what may be one: an app has a name too.
	first, last, name string
	people            []string
	// hosts are the names of a machine, and names what may be one more. serial
	// shows a machine, and so does system, the operating system it has.
	serial, system string
	hosts, names   []string
	// owners are who has it, and makers who made it or changed it. Neither says
	// that the record is about a person: an agent has them too.
	owners, makers []string
	// tag and value are a field that the answer writes as two: a tag of the
	// thing, such as {"key": "Owner", "value": "dana.smith"}.
	tag, value string
	// program is a bot, an app or an organization, and human a person.
	program, human bool
}

// ofPerson are the fields that hold a person when what is in them has a name.
var ofPerson = readWords("user person owner creator createdby author committer modifiedby lastmodifiedby updatedby assignee requester manager employee member")

// userPath is a person written as a path: user:default/dana,
// arn:aws:iam::123456789012:user/dana, a role that dana took, or
// IAMUser:AIDAEXAMPLE:dana.
var userPath = regexp.MustCompile(`(?i)(?:^|:)(?:user[:/](?:.*/)?|assumed-role/[^/]+/|(?:iamuser|assumedrole|federateduser):[^:]+:)([^/]+)$`)

// noOwner is a channel, a page or a team on GitHub, where an owner can be:
// #platform-help, https://wiki.corp.test/platform, @acme/platform.
var noOwner = regexp.MustCompile(`^#|://|^@[^/\s]+/`)

func (o *record) field(key, v string) {
	if v == "" || len(v) > 200 {
		return
	}
	switch key {
	case "mail", "email", "primaryemail", "useremail", "emailaddress", "userprincipalname", "upn", "alternateid", "idpusername", "uniquename":
		if a := addressIn(v); wholeAddress.MatchString(a) {
			o.address = a
		} else if key == "uniquename" || key == "idpusername" {
			o.logins = append(o.logins, v)
		}
	case "login", "username", "samaccountname", "onpremisessamaccountname", "loginname", "accountname", "mailnickname", "nickname":
		if wholeAddress.MatchString(v) {
			o.address = v
		} else {
			o.logins = append(o.logins, v)
		}
	case "firstname", "givenname":
		o.first = v
	case "lastname", "familyname", "surname":
		o.last = v
	case "fullname", "realname", "realnamenormalized", "userfullname", "userdisplayname", "idpfullname", "annotateduser", "useralias":
		o.people = append(o.people, v)
	case "displayname", "displaynamenormalized", "name":
		if o.name == "" || key == "displayname" {
			o.name = v
		}
		o.names = append(o.names, v)
	case "hostname":
		o.names = append(o.names, v)
	case "computername", "machinename", "devicename":
		o.hosts = append(o.hosts, v)
	case "hardwareserial", "serialnumber", "serial", "deviceserialnumber":
		o.serial = v
	case "operatingsystem", "osversion", "ostype", "osplatformversion":
		o.system = v
	case "createdby", "creator", "modifiedby", "lastmodifiedby", "updatedby", "assignee", "requester", "enduserid":
		if m := userPath.FindStringSubmatch(v); m != nil {
			v = m[1]
		}
		o.makers = append(o.makers, v)
	case "owner", "maintainer", "contact":
		if m := userPath.FindStringSubmatch(v); m != nil {
			o.makers = append(o.makers, m[1])
		} else if !noOwner.MatchString(v) {
			o.owners = append(o.owners, v)
		}
	case "key", "tagkey":
		o.tag = v
	case "value", "tagvalue":
		o.value = v
	case "stringvalue":
		o.tag, o.value = o.key, v
	case "botid", "apiappid":
		o.program = true
	case "type", "kind", "object", "@odatatype":
		switch strings.TrimPrefix(strings.ToLower(v), "#microsoft.graph.") {
		case "bot", "app", "application", "organization", "group", "team", "serviceprincipal", "serviceaccount":
			o.program = true
		case "user", "person", "human", "member", "employee", "organization.user":
			o.human = true
		}
	}
}

// tell gives what the record says to h.
func (o *record) tell(h *heard) {
	if tag := cmp.Or(o.tag, o.name); tag != "" && o.value != "" {
		var t record
		t.field(plain(tag), o.value)
		t.tell(h)
	}
	h.owners = append(h.owners, o.owners...)
	for _, m := range o.makers {
		switch {
		case guid.MatchString(m) || !strings.ContainsFunc(m, unicode.IsLetter) || ofSomeSystem(m):
		case strings.Contains(m, " "):
			h.people = append(h.people, m)
		default:
			h.accounts = append(h.accounts, m)
		}
	}
	h.machines = append(h.machines, o.hosts...)
	if o.serial != "" || o.system != "" {
		h.machines = append(h.machines, o.names...)
		o.name = "" // the machine's
		if o.serial != "" {
			h.serials = append(h.serials, o.serial)
		}
	}
	_, domain, _ := strings.Cut(o.address, "@")
	if o.program || strings.HasSuffix(domain, "gserviceaccount.com") {
		return
	}
	h.accounts = append(h.accounts, o.logins...)
	h.people = append(h.people, o.people...)
	if o.first+o.last != "" {
		h.people = append(h.people, strings.TrimSpace(o.first+" "+o.last))
	}
	if o.name != "" && (o.human || o.address != "" || len(o.logins)+len(o.people) > 0 || ofPerson[o.key]) && !ofCompany(o.name, o.address) {
		h.people = append(h.people, o.name)
	}
}
