package schema

import (
	"encoding/json"
	"strings"
	"time"
)

// maxFitRounds bounds the remove-and-retry loop.
const maxFitRounds = 32

// Fit runs one observation through ParseReport inside a minimal report, from
// machine ("" for none). A refused optional field is removed and the check
// retried; a refused required field refuses the whole observation. It returns
// the observation that passed, how many fields it removed, and false when it
// was refused. It changes nothing of o.
func Fit(o Observation, machine string, now time.Time) (Observation, int, bool) {
	o = cloneObservation(o)
	removed := 0
	for round := 0; round < maxFitRounds; round++ {
		ref, refused := probeObservation(o, machine, now)
		if !refused {
			return o, removed, true
		}
		if !removeField(&o, ref) {
			return o, removed, false
		}
		removed++
	}
	return o, removed, false
}

// probeObservation returns the refusal of o, if any. A whole-report or block
// refusal comes back as one with an empty field, which cannot be removed.
func probeObservation(o Observation, machine string, now time.Time) (Refusal, bool) {
	rep := Report{
		SchemaVersion: Version2,
		Collector:     o.Collector,
		ReportedAt:    now.UTC().Format("2006-01-02T15:04:05Z"),
		Machine:       machine,
		Observations:  []Observation{o},
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return Refusal{Index: WholeReport}, true
	}
	_, refusals := ParseReport(raw, now)
	if len(refusals) == 0 {
		return Refusal{}, false
	}
	r := refusals[0]
	if r.Index != 0 || r.Block != "" {
		return Refusal{Index: WholeReport}, true
	}
	return r, true
}

// removeField drops the field a refusal names when it is optional. It
// returns false when the field is required, is absent already, or cannot be
// named.
func removeField(o *Observation, r Refusal) bool {
	if r.Index != 0 || r.Field == "" {
		return false
	}
	top, rest, _ := strings.Cut(r.Field, ".")
	inner, _, _ := strings.Cut(rest, ".")
	switch top {
	case "evidence":
		if inner == "" || inner == "kind" {
			return false
		}
		if _, ok := o.Evidence[inner]; !ok {
			return false
		}
		delete(o.Evidence, inner)
	case "attributes":
		if inner == "" {
			return false
		}
		if _, ok := o.Attributes[inner]; !ok {
			return false
		}
		delete(o.Attributes, inner)
	case "keys":
		if len(o.Keys) == 0 {
			return false
		}
		var keep []string
		for _, k := range o.Keys {
			if _, ok := ParseKey(k); ok {
				keep = append(keep, k)
			}
		}
		if len(keep) == len(o.Keys) {
			keep = nil
		}
		o.Keys = keep
	case "person":
		if o.Kind == KindLead || o.Person == "" {
			return false
		}
		o.Person = ""
	default:
		return false
	}
	return true
}

func cloneObservation(o Observation) Observation {
	if o.Evidence != nil {
		ev := make(Evidence, len(o.Evidence))
		for k, v := range o.Evidence {
			ev[k] = v
		}
		o.Evidence = ev
	}
	if o.Attributes != nil {
		at := make(Attributes, len(o.Attributes))
		for k, v := range o.Attributes {
			at[k] = v
		}
		o.Attributes = at
	}
	o.Keys = append([]string(nil), o.Keys...)
	if len(o.Keys) == 0 {
		o.Keys = nil
	}
	return o
}
