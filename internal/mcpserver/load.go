package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

// maxReport is the largest report file the server reads.
var maxReport int64 = 256 << 20

// maxEntry is the largest agent or observation it takes. The schema's own
// limits keep every entry well below it.
const maxEntry = 16 << 20

// report is what the server keeps of a report file. An agent's entry can be
// large and few are asked for, so it keeps a row for each agent and the place of
// the rest in the file.
type report struct {
	path string
	info os.FileInfo
	// stamp ties a cursor to this report.
	stamp      string
	madeAt     time.Time
	pseudonyms bool

	rows       []row // the agents in the order of the lists, then the records with no id
	byID       map[string]int
	sightings  map[hash]sighting
	sources    []schema.SourceEntry
	notCovered []string
	blanks     []schema.Recommendation

	agentsOf map[string]int // how many rows each source has

	leads, setups, setupsWithFindings int
}

// row is one agent, or one record of an agent with no id.
type row struct {
	span
	id, name, kind, key     string
	aliases                 []string
	owner, ownerState       string
	risksState              string
	band, action            string
	score                   int
	scored, minimum         bool
	risks, devices, sources []string
}

// span is the place of an entry in the report file.
type span struct {
	at int64
	n  int
}

type hash = [sha256.Size]byte

// sighting is one observation: what one source saw at one time.
type sighting struct {
	span
	when  int64 // in Unix seconds
	agent bool  // it is about an agent
	named bool  // an agent's entry was built from it
}

// What the server says of a column. "Not checked" is never "none".
const (
	ownerKnown     = "known"
	ownerSuggested = "suggested"
	riskFound      = "found"
	noneFound      = "none_found"
	notChecked     = "not_checked"
	notScored      = "not_scored"
)

// fault is why a report cannot be used. It follows "The report X ".
type fault string

func (f fault) Error() string { return string(f) }

const (
	runAgain = " Ask the person you work with to run trustabl-discover in a terminal to make a new one."

	faultDamaged  = fault("is damaged, or is not a report of Trustabl Discover." + runAgain)
	faultNewer    = fault("was made by a newer version of trustabl-discover than this one. Ask the person you work with to update trustabl-discover and to start this server again.")
	faultVersion1 = fault("is in schema version 1, which holds no agents." + runAgain)
	faultMachine  = fault("is of trustabl-discover endpoint, which lists what is on one machine and does not make agents of it." + runAgain)
	faultRepos    = fault("is of trustabl-discover code, which lists what is in repos and does not make agents of it." + runAgain)
	faultFile     = fault("is not a plain file.")
	faultNotOwn   = fault("belongs to another user of this machine, or other users can write to it. To answer from it anyway, name it with --report FILE in this server's settings.")
)

// load gives the report to answer from, and its open file, which the caller
// closes. The file is read again only when it is not the one that was read last.
// It is not kept open between questions: on Windows that would keep the user
// from moving the folder it is in.
func (s *server) load(ctx context.Context) (*report, *os.File, error) {
	path, err := s.Find()
	if err != nil && !errors.Is(err, ErrNoReport) {
		err = refusal("The newest report could not be looked up: " + clean(err.Error()) + ". " +
			"To go around this, name a report with --report FILE in this server's settings.")
	}
	if err != nil {
		return nil, nil, err
	}
	f, info, err := openSoon(ctx, path)
	if err != nil {
		return nil, nil, s.unusable(path, err)
	}
	if s.Own != nil && !s.Own(info) {
		_ = f.Close()
		return nil, nil, s.unusable(path, faultNotOwn)
	}
	if last := s.last; last != nil && last.path == path && os.SameFile(last.info, info) &&
		last.info.Size() == info.Size() && last.info.ModTime().Equal(info.ModTime()) {
		return last, f, nil
	}
	s.last = nil // before the next one is read, so that memory never holds both
	r, err := read(ctx, f, info.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, s.unusable(path, err)
	}
	r.path, r.info = path, info
	s.last = r
	return r, f, nil
}

// unusable says why the report at path gives no answer.
func (s *server) unusable(path string, err error) error {
	var (
		why  fault
		file *fs.PathError
	)
	switch {
	case errors.As(err, &why):
	case errors.Is(err, fs.ErrNotExist):
		why = "is not there." + runAgain
	case errors.As(err, &file):
		why = fault("could not be read: " + clean(file.Err.Error()) + ".")
	default:
		why = "could not be read."
	}
	return refusal("The report " + strconv.Quote(clean(s.short(path))) + " " + string(why))
}

// short is path with the user's home folder as ~.
func (s *server) short(path string) string {
	if s.Home != "" {
		if rel, err := filepath.Rel(s.Home, path); err == nil && filepath.IsLocal(rel) {
			path = "~/" + rel
		}
	}
	return filepath.ToSlash(path)
}

// openSoon is open with half a second of patience. On Windows a file that a run
// is replacing can be missing or locked for a moment.
func openSoon(ctx context.Context, path string) (*os.File, os.FileInfo, error) {
	for try := 0; ; try++ {
		f, info, err := open(path)
		var why fault
		if err == nil || errors.As(err, &why) || try == 25 {
			return f, info, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, err
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// open opens a report file. It goes through os.Root, which on Windows lets a run
// replace the file while it is open here.
func open(path string) (*os.File, os.FileInfo, error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	// Before it is opened: to open a pipe is to wait for its other end.
	info, err := root.Stat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, faultFile
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	if info, err = f.Stat(); err == nil && info.Size() > maxReport {
		err = fault(fmt.Sprintf("is larger than %d MiB, the most this server reads.", maxReport>>20))
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// read reads a report in one pass and never holds more of its text than one
// entry.
func read(ctx context.Context, f io.ReaderAt, size int64) (*report, error) {
	r := &report{sightings: map[hash]sighting{}}
	var (
		version, madeAt, machine string
		run                      *struct {
			ID            string `json:"id"`
			Pseudonymized bool   `json:"pseudonymized"`
		}
	)
	dec := json.NewDecoder(io.NewSectionReader(f, 0, size))
	err := eachField(dec, func(name string) error {
		switch name {
		case "schema_version":
			return dec.Decode(&version)
		case "reported_at":
			return dec.Decode(&madeAt)
		case "machine": // the one a report speaks for; a whole run names none
			return dec.Decode(&machine)
		case "run":
			return dec.Decode(&run)
		case "sources":
			return dec.Decode(&r.sources)
		case "recommendations":
			return dec.Decode(&r.blanks)
		case "not_covered":
			return dec.Decode(&r.notCovered)
		case "agents":
			return eachEntry(ctx, dec, r.addAgent)
		case "observations":
			return eachEntry(ctx, dec, r.addSighting)
		case "setups":
			return eachEntry(ctx, dec, r.addSetup)
		}
		return dec.Decode(new(json.RawMessage))
	})
	if err == nil {
		if _, end := dec.Token(); end != io.EOF {
			err = faultDamaged
		}
	}
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		version = versionOf(f, size) // it can come after what could not be read
	}
	switch made, timeErr := time.Parse(time.RFC3339, madeAt); {
	case version == schema.Version1:
		return nil, faultVersion1
	case version != "" && version != schema.Version2:
		return nil, faultNewer
	case version == "" || err != nil || timeErr != nil:
		return nil, faultDamaged
	case run == nil || machine != "":
		return nil, faultMachine
	case len(r.rows) == 0 && len(r.sources) == 1 && r.sources[0].ID == "code":
		return nil, faultRepos
	default:
		r.madeAt, r.pseudonyms = made.UTC(), run.Pseudonymized
	}
	r.stamp = stamp(run.ID, madeAt, strconv.FormatInt(size, 10))
	return r, r.finish(f)
}

// versionOf reads nothing but the schema version of a report.
func versionOf(f io.ReaderAt, size int64) (version string) {
	dec := json.NewDecoder(io.NewSectionReader(f, 0, size))
	_ = eachField(dec, func(name string) error {
		if name == "schema_version" {
			return cmp.Or(dec.Decode(&version), io.EOF)
		}
		return dec.Decode(new(json.RawMessage))
	})
	return version
}

// eachField calls f for each field of the object that dec is at. f reads the
// field's value.
func eachField(dec *json.Decoder, f func(name string) error) error {
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return cmp.Or(err, error(faultDamaged))
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return err
		}
		if err := f(name.(string)); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

// eachEntry calls f for each object of the list that dec is at. raw is good
// until f returns.
func eachEntry(ctx context.Context, dec *json.Decoder, f func(raw json.RawMessage, at span) error) error {
	start, err := dec.Token()
	if err != nil || start == nil { // null is an empty list
		return err
	}
	if start != json.Delim('[') {
		return faultDamaged
	}
	var raw json.RawMessage
	for dec.More() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if raw[0] != '{' || len(raw) > maxEntry {
			return faultDamaged
		}
		if err := f(raw, span{dec.InputOffset() - int64(len(raw)), len(raw)}); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func (r *report) addAgent(raw json.RawMessage, at span) error {
	var a schema.Agent
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	w := row{
		span: at, id: a.ID, aliases: a.Aliases, name: a.Name, kind: a.AgentType, key: a.PrimaryKey,
		band: a.Band, action: a.Action, minimum: a.ScorePartial, devices: a.Devices, sources: a.Sources,
	}
	w.owner, w.ownerState = ownerOf(a)
	w.risksState = risksState(a)
	for _, risk := range a.Risks {
		w.risks = append(w.risks, risk.Signal+" ("+risk.Severity+")")
	}
	if a.Score != nil {
		w.score, w.scored = *a.Score, true
	}
	if a.Band == "" {
		w.band = notScored
	}
	r.rows = append(r.rows, w)
	for _, name := range a.Observations {
		if h, ok := hashOfHex(name); ok {
			seen := r.sightings[h]
			seen.named = true
			r.sightings[h] = seen
		}
	}
	return nil
}

func ownerOf(a schema.Agent) (owner, state string) {
	switch {
	case a.Owner == nil && a.Unowned:
		return "", noneFound
	case a.Owner == nil:
		return "", notChecked
	}
	owner = cmp.Or(a.Owner.Person, a.Owner.Account)
	if a.Owner.Strength == "weak" {
		return owner, ownerSuggested
	}
	return owner, ownerKnown
}

func risksState(a schema.Agent) string {
	switch {
	case len(a.Risks) > 0:
		return riskFound
	case slices.Contains(a.NotChecked, "risks"):
		return notChecked
	}
	return noneFound
}

func (r *report) addSighting(raw json.RawMessage, at span) error {
	var o struct {
		Kind       string `json:"kind"`
		ObservedAt string `json:"observed_at"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return err
	}
	if o.Kind == schema.KindLead {
		r.leads++
	}
	h, err := contentHash(raw)
	if err != nil {
		return err
	}
	when, _ := time.Parse(time.RFC3339, o.ObservedAt) // one with no time counts as the oldest
	seen := r.sightings[h]
	seen.span, seen.when, seen.agent = at, when.Unix(), o.Kind == schema.KindAgent
	r.sightings[h] = seen
	return nil
}

func (r *report) addSetup(raw json.RawMessage, _ span) error {
	var s schema.Setup
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	r.setups++
	if s.Findings != (schema.Findings{}) {
		r.setupsWithFindings++
	}
	return nil
}

// finish adds the records that no agent was built from, puts the rows in order
// and makes the index of their ids.
func (r *report) finish(f io.ReaderAt) error {
	for h, seen := range r.sightings {
		if seen.n == 0 { // an agent's entry names it, and it is not in the file
			delete(r.sightings, h)
		} else if seen.agent && !seen.named {
			if err := r.addRecord(f, seen.span); err != nil {
				return err
			}
		}
	}
	slices.SortFunc(r.rows, inOrder)
	r.byID, r.agentsOf = make(map[string]int, len(r.rows)), map[string]int{}
	index := func(id string, i int) {
		if _, taken := r.byID[id]; !taken && id != "" {
			r.byID[id] = i
		}
	}
	for i, w := range r.rows {
		index(w.id, i)
		for _, id := range w.sources {
			r.agentsOf[id]++
		}
	}
	// An agent's own id wins over another one's id of before.
	for i, w := range r.rows {
		for _, id := range w.aliases {
			index(id, i)
		}
	}
	return nil
}

// addRecord adds a row for a record of an agent that no entry was built from:
// its keys were too weak to give it an id.
func (r *report) addRecord(f io.ReaderAt, at span) error {
	raw, err := at.read(f)
	if err != nil {
		return err
	}
	var o schema.Observation
	if err := json.Unmarshal(raw, &o); err != nil {
		return faultDamaged
	}
	w := row{span: at, name: o.Name, kind: o.AgentType, band: notScored, ownerState: notChecked, risksState: notChecked}
	if len(o.Keys) > 0 {
		w.key = o.Keys[0]
	}
	if o.Connector != "" {
		w.sources = []string{o.Connector}
	}
	if device, ok := strings.CutPrefix(o.Source, "device:"); ok {
		w.devices = []string{device}
	}
	r.rows = append(r.rows, w)
	return nil
}

// inOrder puts the highest score first, then the agents with no score, then the
// records with no id.
func inOrder(a, b row) int {
	rank := func(w row) int {
		switch {
		case w.id == "":
			return 2
		case !w.scored:
			return 1
		}
		return 0
	}
	if c := cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.score, a.score)); c != 0 {
		return c
	}
	return cmp.Or(strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), cmp.Compare(a.at, b.at))
}

// read reads the entry again.
func (s span) read(f io.ReaderAt) ([]byte, error) {
	raw := make([]byte, s.n)
	_, err := f.ReadAt(raw, s.at)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return raw, nil
}

// contentHash is the name an agent's entry gives an observation: the SHA-256 of
// its JSON with the keys in order and without its time. It is worked out from
// the file's own text, so a field this version does not know still counts.
func contentHash(raw []byte) (hash, error) {
	fields, err := decode(raw)
	if err != nil {
		return hash{}, err
	}
	delete(fields, "observed_at")
	var doc bytes.Buffer
	enc := json.NewEncoder(&doc)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return hash{}, err
	}
	return sha256.Sum256(bytes.TrimSuffix(doc.Bytes(), []byte("\n"))), nil
}

// decode reads any JSON object. Numbers stay as they are written.
func decode(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var fields map[string]any
	err := dec.Decode(&fields)
	return fields, err
}

func hashOfHex(s string) (h hash, ok bool) {
	if len(s) != hex.EncodedLen(len(h)) {
		return h, false
	}
	_, err := hex.Decode(h[:], []byte(s))
	return h, err == nil
}

// stamp is a short name for its parts.
func stamp(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:4])
}
