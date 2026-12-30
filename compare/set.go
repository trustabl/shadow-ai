package compare

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/trustabl/shadow-ai/schema"
)

// Keep is how long something is kept that no run could check again.
const Keep = 90 * 24 * time.Hour

// Place is one thing a source reads: an account, an organization, a repo, the
// home folder of a person. It is its kind and a hash, such as org:3f2a9c0b1d4e,
// so two can be compared and it says nothing else. A place of the kind account
// says whose data was read, and one of the kind part names a side of a source
// that can fail on its own.
type Place string

// PlaceOf is the place that these parts name. How a place is made from its parts
// decides what earlier runs are compared with, so it stays the same.
func PlaceOf(kind string, parts ...string) Place {
	h := sha256.New()
	for _, p := range parts {
		_ = binary.Write(h, binary.BigEndian, uint64(len(p)))
		_, _ = io.WriteString(h, p)
	}
	return Place(kind + ":" + short(h.Sum(nil)))
}

func short(sum []byte) string { return hex.EncodeToString(sum)[:12] }

const (
	accountKind = "account:"
	partKind    = "part:"
	// UnknownAccount is the account of a source that does not say which one it
	// read.
	UnknownAccount Place = accountKind + "?"

	anyOfKind = "*"
)

// Every is all places of a kind there are, also those that are no more. A source
// that read them all covers each of them.
func Every(kind string) Place { return Place(kind + ":" + anyOfKind) }

// Way is how a source was read. Two reads that left out the same things have the
// same Way, so what only one of them shows is a change.
type Way string

const (
	// Full is a read that left nothing out.
	Full Way = ""
	// Flaky is a read that was cut short, by a time limit for example. The next one
	// is never cut in the same place, so it is like no other read.
	Flaky Way = "?"
	// otherVersion comes before the way of a read by another version of the program or
	// of its detection data, which finds other things.
	otherVersion = "!"
)

func (w Way) byOther() bool { return strings.HasPrefix(string(w), otherVersion) }

// plain is the way whatever version read.
func (w Way) plain() Way { return Way(strings.TrimPrefix(string(w), otherVersion)) }

func (w Way) asOther() Way { return otherVersion + w.plain() }

// WayOf is the Way of a read that left out what these gaps say, every time.
func WayOf(gaps ...string) Way {
	if len(gaps) == 0 {
		return Full
	}
	gaps = sorted(gaps)
	sum := sha256.Sum256([]byte(strings.Join(gaps, "\n")))
	return Way(short(sum[:]))
}

// Run is what one run saw. Rules is the version of the program and of its
// detection data: another version finds other things.
type Run struct {
	At     time.Time
	Rules  string
	Reads  []Read
	Agents []Agent
}

// Read is how the run read one source. Status is the word of the report's
// sources block, Places is all that the source covered, and Way says how it was read:
// one that counts as read in full can still have passed something over, such as a file
// that nobody can make sense of. Tool is the version of another program that the source
// was read with, and "" when there was no use for one.
type Read struct {
	Source, Status string
	Places         []Place
	Way            Way
	Tool           string
}

// Agent is one agent of the report and which sources say what of it.
type Agent struct {
	ID         string
	Aliases    []string
	Name, Type string
	Repo       string
	Devices    []string
	// Owner is an address or the name of an account, and "" when nobody is known.
	Owner     string
	OwnerFrom []string
	// Band is the score band as the report shows it, and Base the one without the
	// points for time.
	Band, Base, Stage string
	// Seen is where sources list the agent, and Also where they only say something
	// of it.
	Seen, Also []Sighting
	Touches    []Touch
	// Cut: it reaches more than the report lists.
	Cut bool
}

// Sighting is an agent in one source. Use says that the source only shows it
// while it is used: that it does not show it another time proves nothing. More says that
// the agent reaches more than the source can name, such as the tools of a list that its
// code makes while it runs.
type Sighting struct {
	Source string
	Places []Place
	Way    Way
	Use    bool
	More   bool
}

// Touch is one thing an agent reaches, and the sources that say so.
type Touch struct {
	Kind, Value string
	From        []string
}

// Set is what the runs up to now saw, as far as the next one needs it.
type Set struct{ file file }

// The stored form. Times are UTC in whole seconds and always written in the same
// way, so they compare as text. Tools is the last Tool of each source that had one.
type file struct {
	Version int               `json:"version"`
	At      string            `json:"at"`
	Rules   string            `json:"rules"`
	Tools   map[string]string `json:"tools,omitempty"`
	Reads   list[read]        `json:"reads"`
	Agents  list[*agent]      `json:"agents"`
}

// list is read one part at a time and refused at the first that is not valid. So a file
// of a great many bad ones does not take the memory of all of them.
type list[T interface{ wrong() bool }] []T

func (l *list[T]) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if first, err := dec.Token(); err != nil || first != json.Delim('[') {
		return errors.New("not a list")
	}
	for dec.More() {
		var part T
		if err := dec.Decode(&part); err != nil {
			return err
		}
		if part.wrong() {
			return errors.New("a part is not valid")
		}
		*l = append(*l, part)
	}
	return nil
}

// read is the last time a source was read in these places. Full is the last time
// nothing of them was left out.
type read struct {
	Source string  `json:"source"`
	Places []Place `json:"places"`
	Way    Way     `json:"way,omitempty"`
	Last   string  `json:"last"`
	Full   string  `json:"full,omitempty"`
}

type agent struct {
	ID      string         `json:"id"`
	Aliases []string       `json:"aliases,omitempty"`
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Repo    string         `json:"repo,omitempty"`
	Devices []string       `json:"devices,omitempty"`
	Band    string         `json:"band,omitempty"`
	Base    string         `json:"base,omitempty"`
	Stage   string         `json:"stage,omitempty"`
	Owner   *fact          `json:"owner,omitempty"`
	Instead list[instead]  `json:"instead,omitempty"`
	Seen    list[sighting] `json:"seen"`
	Also    list[sighting] `json:"also,omitempty"`
	Touches list[fact]     `json:"touches,omitempty"`
	Cut     bool           `json:"cut,omitempty"`
}

// sighting is what a source said of an agent the last time it could. What is known from
// it is as a read in Way showed it. When a later read was worse, Basis is when that was,
// and Latest how the source was read the last time.
//
// Lapsed says that what it said is dropped, because nobody could check it for too long.
// It still says that the source had seen the agent.
//
// Apart says why the band and the stage that are kept can differ from later ones without
// a change, as far as this source goes: one of the words of NotCompared.Why. With
// WhyFirstRead they were worked out without it.
//
// More says, as in Sighting, that it did not name all that the agent reaches, and
// LatestMore the same of the last time.
type sighting struct {
	Source     string  `json:"source"`
	Places     []Place `json:"places"`
	Way        Way     `json:"way,omitempty"`
	Last       string  `json:"last"`
	Basis      string  `json:"basis,omitempty"`
	Latest     Way     `json:"latest,omitempty"`
	Use        bool    `json:"use,omitempty"`
	Lapsed     bool    `json:"lapsed,omitempty"`
	Apart      string  `json:"apart,omitempty"`
	More       bool    `json:"more,omitempty"`
	LatestMore bool    `json:"latest_more,omitempty"`
}

// latest is how the source was read when it last saw the agent.
func (s sighting) latest() Way {
	if s.Basis != "" {
		return s.Latest
	}
	return s.Way.plain()
}

// renew makes the last read the one that what is known is from.
func (s *sighting) renew() {
	if s.Basis != "" {
		s.Way, s.More = s.Latest, s.LatestMore
	}
	s.Way, s.Basis, s.Latest, s.LatestMore = s.Way.plain(), "", Full, false
}

// ways is how the source was read each time that it said something of the agent, as far
// as the sighting can tell. kept is fact.Kept of the source.
func (s sighting) ways(kept string) []Way {
	var out []Way
	if kept == "" || kept == cmp.Or(s.Basis, s.Last) {
		out = append(out, s.Way.plain())
	}
	if kept == "" {
		out = append(out, s.latest())
	}
	return out
}

// fact is an owner, which has no Kind, or a touch. Kept is when a source last said it,
// for those of From that did not in every read that their sighting tells of.
//
// Unnamed says that no source names the touch any more, and that it is kept only because
// they do not name all that the agent reaches. That was counted when it began, and the
// band and the stage do without it since.
type fact struct {
	Kind    string            `json:"kind,omitempty"`
	Value   string            `json:"value"`
	From    []string          `json:"from"`
	Kept    map[string]string `json:"kept,omitempty"`
	Unnamed bool              `json:"unnamed,omitempty"`
}

// instead is an owner that a report named while the one that is kept could not be
// checked, and that its source may have named before: Why is the reason, as in
// NotCompared. The report names one owner, so it is kept until its source is read again.
// It has no Value when the owner is not known, because nobody could check it for too long.
type instead struct {
	Value  string `json:"value,omitempty"`
	Source string `json:"source"`
	Why    string `json:"why"`
}

func (i instead) wrong() bool {
	return i.Value != "" && !isText(i.Value) || !sourceShape.MatchString(i.Source) || !slices.Contains(schema.ChangeWhys, i.Why)
}

const (
	setVersion = 1
	timeLayout = "2006-01-02T15:04:05Z"
	maxText    = 1024
)

func stampOf(t time.Time) string { return t.UTC().Format(timeLayout) }

// At is when the last run was.
func (s *Set) At() time.Time {
	at, _ := time.Parse(timeLayout, s.file.At)
	return at
}

// Encode is the set as a file holds it. The same set gives the same bytes.
func (s *Set) Encode() ([]byte, error) {
	if err := s.file.check(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(s.file)
	if err != nil {
		return nil, errors.New("compare: cannot encode what this run saw")
	}
	return append(data, '\n'), nil
}

// Decode reads a set and checks every part of it. The errors say what is wrong
// and never hold a value.
func Decode(data []byte) (*Set, error) {
	damaged := errors.New("is damaged")
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil { // also when more comes after it
		return nil, damaged
	}
	if head.Version > setVersion {
		return nil, errors.New("was written by a newer version of trustabl-discover")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	s := &Set{}
	if err := dec.Decode(&s.file); err != nil {
		return nil, damaged
	}
	if err := s.file.check(); err != nil {
		return nil, fmt.Errorf("is damaged: %w", err)
	}
	return s, nil
}

var (
	idShape     = regexp.MustCompile(`^dsc_[0-9a-f]{16}$`)
	sourceShape = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	placeShape  = regexp.MustCompile(`^(?:[a-z]+:(?:[0-9a-f]{12}|\*)|account:\?)$`)
	wayShape    = regexp.MustCompile(`^!?(?:|\?|[0-9a-f]{12})$`)
	typeShape   = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)
	bands       = []string{"", "low", "medium", "high"}
	stages      = []string{"", "unconstrained", "observed", "constrained", "isolated"} // the weakest first
	aparts      = []string{"", schema.WhyPartial, schema.WhyNotNamed, schema.WhyOtherVersion, schema.WhyFirstRead}
)

// check says what is wrong with a set and where, without a value of it.
func (f *file) check() error {
	if f.Version != setVersion {
		return errors.New("the version is not known")
	}
	if !isStamp(f.At) || !isText(f.Rules) {
		return errors.New("the run it is from is not valid")
	}
	for source, version := range f.Tools {
		if !sourceShape.MatchString(source) || !isText(version) {
			return errors.New("tools is not valid")
		}
	}
	for i, r := range f.Reads {
		if r.wrong() {
			return fmt.Errorf("reads[%d] is not valid", i)
		}
	}
	ids := map[string]bool{}
	for i, a := range f.Agents {
		if a == nil {
			return fmt.Errorf("agents[%d] is not valid", i)
		}
		for _, id := range append([]string{a.ID}, a.Aliases...) {
			if !idShape.MatchString(id) {
				return fmt.Errorf("agents[%d] has an id that is not valid", i)
			}
			if ids[id] {
				return fmt.Errorf("agents[%d] has the id of another agent", i)
			}
			ids[id] = true
		}
		if field := a.wrongField(); field != "" {
			return fmt.Errorf("agents[%d].%s is not valid", i, field)
		}
	}
	return nil
}

func (r read) wrong() bool {
	return !sourceShape.MatchString(r.Source) || !arePlaces(r.Places) || !wayShape.MatchString(string(r.Way)) || !isStamp(r.Last) || r.Full != "" && !isStamp(r.Full)
}

func (a *agent) wrong() bool { return a == nil || a.wrongField() != "" }

// wrongField is the field of an agent that is not valid, or "".
func (a *agent) wrongField() string {
	switch {
	case !isText(a.Name):
		return "name"
	case !typeShape.MatchString(a.Type):
		return "type"
	case a.Repo != "" && !isText(a.Repo):
		return "repo"
	case slices.ContainsFunc(a.Devices, func(d string) bool { return !isText(d) }):
		return "devices"
	case !slices.Contains(bands, a.Band) || !slices.Contains(bands, a.Base):
		return "band"
	case !slices.Contains(stages, a.Stage):
		return "stage"
	case len(a.Seen) == 0 || slices.ContainsFunc(a.Seen, sighting.wrong):
		return "seen"
	case slices.ContainsFunc(a.Also, sighting.wrong):
		return "also"
	case a.Owner != nil && (a.Owner.Kind != "" || a.Owner.Unnamed || a.wrongFact(*a.Owner)):
		return "owner"
	case slices.ContainsFunc(a.Instead, instead.wrong):
		return "instead"
	case slices.ContainsFunc(a.Touches, func(f fact) bool { return !slices.Contains(touchKinds, f.Kind) || a.wrongFact(f) }):
		return "touches"
	}
	return ""
}

// touchKinds are the kinds of a touch: every fact of the changes block that is
// not about the agent itself.
var touchKinds = slices.DeleteFunc(slices.Clone(schema.ChangeFacts), func(f string) bool {
	return f == schema.FactOwner || f == schema.FactBand || f == schema.FactStage || f == schema.FactPlatform
})

func (s sighting) wrong() bool {
	return !sourceShape.MatchString(s.Source) || !arePlaces(s.Places) || !wayShape.MatchString(string(s.Way)) || !isStamp(s.Last) ||
		s.Basis != "" && !isStamp(s.Basis) || !wayShape.MatchString(string(s.Latest)) || !slices.Contains(aparts, s.Apart)
}

func (f fact) wrong() bool { return !isText(f.Value) || len(f.From) == 0 }

// wrongFact: a fact is said by sources that saw the agent.
func (a *agent) wrongFact(f fact) bool {
	if f.wrong() || slices.ContainsFunc(f.From, func(s string) bool { return !a.names(s) }) {
		return true
	}
	for s, last := range f.Kept {
		if !slices.Contains(f.From, s) || !isStamp(last) {
			return true
		}
	}
	return false
}

func isStamp(s string) bool {
	at, err := time.Parse(timeLayout, s)
	return err == nil && at.Format(timeLayout) == s
}

func isText(s string) bool {
	return s != "" && len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func arePlaces(list []Place) bool {
	return len(list) > 0 && !slices.ContainsFunc(list, func(p Place) bool { return !placeShape.MatchString(string(p)) })
}

// names reports whether a source says anything of the agent.
func (a *agent) names(source string) bool {
	return a.has(func(s sighting) bool { return s.Source == source && !s.Lapsed })
}

func (a *agent) has(is func(sighting) bool) bool {
	return slices.ContainsFunc(a.Seen, is) || slices.ContainsFunc(a.Also, is)
}

// sorted is list in order, each value once, and nil when there is none.
func sorted[S ~string](list []S) []S {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func bySighting(a, b sighting) int {
	return cmp.Or(cmp.Compare(a.Source, b.Source), slices.Compare(a.Places, b.Places))
}

func byFact(a, b fact) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Value, b.Value))
}
