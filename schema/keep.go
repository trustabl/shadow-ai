package schema

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// NameOr is the first of names that the rule for an agent's name takes (the label
// check, with the name's length limit), or fallback. A platform lets its users name
// an agent anything, and losing a name costs far less than losing the agent's
// record over it, so a connector sends the first one that fits.
func NameOr(fallback string, names ...string) string {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" && checkLabel(name, maxNameLen) == "" {
			return name
		}
	}
	return fallback
}

// KeepEvidenceValues applies the rule for a list field of a kind of evidence. It
// returns values as a set, in order, holding only those the field's check takes
// and at most as many as the field takes, with how many distinct values it left
// out. One odd value should not cost the agent its record, because the whole
// observation would be refused. A kind or field the schema does not have keeps
// nothing.
func KeepEvidenceValues(kind, field string, values []string) (kept []string, leftOut int) {
	set := sortedSet(append([]string{}, values...))
	check := evidenceFieldCheck(kind, field)
	if check == nil {
		return nil, len(set)
	}
	for _, v := range set {
		raw, err := json.Marshal([]string{v})
		if err != nil {
			leftOut++
			continue
		}
		if _, why := check(raw, time.Time{}); why == "" {
			kept = append(kept, v)
		} else {
			leftOut++
		}
	}
	if len(kept) > maxPlatformItems {
		leftOut += len(kept) - maxPlatformItems
		kept = kept[:maxPlatformItems]
	}
	// A field may take fewer than maxPlatformItems, so trim to what it takes.
	// The loop only trims for too many items, the one rule on a whole list that
	// a list field has today. Any other whole-list rule would need its own check.
	for len(kept) > 0 {
		raw, err := json.Marshal(kept)
		if err != nil {
			return nil, leftOut + len(kept)
		}
		if _, why := check(raw, time.Time{}); why != ReasonTooMany {
			break
		}
		kept = kept[:len(kept)-1]
		leftOut++
	}
	return kept, leftOut
}

// KeepEvidenceValue applies the rule for a single string field of a kind of
// evidence. It reports whether the field takes value, so a connector can leave out
// one value the schema would refuse instead of losing the observation.
func KeepEvidenceValue(kind, field, value string) bool {
	check := evidenceFieldCheck(kind, field)
	if check == nil {
		return false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	_, why := check(raw, time.Time{})
	return why == ""
}

// KeepTouch reports whether the schema takes value as a touch of kind, so one odd
// name is left out and never costs an agent its entry.
func KeepTouch(kind, value string) bool {
	return slices.Contains(touchKinds, kind) && checkTouchValue(kind)(value) == ""
}

// evidenceFieldCheck is the check of a field of a kind of evidence, or nil when
// the schema has no such kind or field. Connectors write version 2 observations,
// so a kind is looked up as version 2 does: among the version 1 kinds first, then
// among those only version 2 knows.
func evidenceFieldCheck(kind, field string) func(json.RawMessage, time.Time) (any, string) {
	fields, known := evidenceSchema[kind]
	if !known {
		fields = evidenceSchemaV2[kind]
	}
	for _, f := range fields {
		if f.name == field {
			return f.check
		}
	}
	return nil
}

// KeepAttributeValue applies the rule for a field of the attributes of an
// observation of kind, as KeepEvidenceValue does for evidence. value is a string,
// or a list of strings for a field that holds one.
func KeepAttributeValue(kind, field string, value any) bool {
	for _, f := range attributeSchema[kind] {
		if f.name != field {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return false
		}
		_, why := f.check(raw, time.Time{})
		return why == ""
	}
	return false
}
