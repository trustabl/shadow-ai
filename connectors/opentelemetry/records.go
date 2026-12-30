package opentelemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// The attributes that are read from the log records of coding agents. They are the
// whole allowlist: any other one is dropped while its line is parsed, before its
// value is looked at. A record's body and severity are not read at all.
//
// None of these holds what a person or a model wrote. An address says who uses the
// program. The id of a session only tells it from others, and is hashed at once.
const (
	logEvent = "event.name"

	// Who. A company can add the person itself, on the record or on the resource.
	logEmail        = "user.email"
	logPerson       = "enduser.id"
	logSession      = "session.id"
	logConversation = "conversation.id"

	// On which machine. These are on the resource.
	logSystem   = "os.type"
	logHostID   = "host.id"
	logHostName = "host.name"

	// Which MCP servers, and whether it asks before it acts. Which of these counts
	// on which event is in programs.go.
	logStatus     = "status"
	logServer     = "server_name"
	logServers    = "mcp_servers"
	logPermission = "permission_mode"
	logFromMode   = "from_mode"
	logToMode     = "to_mode"
	logMode       = "mode"
	logApproval   = "approval_mode"
	logFinished   = "approvalMode"
	logPolicy     = "approval_policy"
	logSandbox    = "sandbox_policy"
)

// The longest text that is kept of an attribute. A longer one is no name and no id,
// and is taken as not there.
const (
	maxLogText = 512
	maxServers = 64 << 10 // the names of all the servers are one text
)

var logAttributes = map[string]int{
	logEvent: maxLogText,
	logEmail: maxLogText, logPerson: maxLogText, logSession: maxLogText, logConversation: maxLogText,
	logSystem: maxLogText, logHostID: maxLogText, logHostName: maxLogText,
	logStatus: maxLogText, logServer: maxLogText, logServers: maxServers,
	logPermission: maxLogText, logFromMode: maxLogText, logToMode: maxLogText, logMode: maxLogText,
	logApproval: maxLogText, logFinished: maxLogText, logPolicy: maxLogText, logSandbox: maxLogText,
}

// logBatch is one line of log records, with the fields that are read.
type logBatch struct {
	Resources []struct {
		Resource struct {
			Attributes logFields `json:"attributes"`
		} `json:"resource"`
		Scopes []struct {
			Scope struct {
				Name string `json:"name"`
			} `json:"scope"`
			Records []struct {
				Time       nanos     `json:"timeUnixNano"`
				Observed   nanos     `json:"observedTimeUnixNano"`
				Attributes logFields `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

// nanos is a time in nanoseconds since 1970, which OTLP writes as text. An odd one,
// and one before a report's first, is none.
type nanos int64

var earliest = nanos(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())

func (n *nanos) UnmarshalJSON(raw []byte) error {
	if v, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64); err == nil && nanos(v) >= earliest {
		*n = nanos(v)
	}
	return nil
}

// logFields are the attributes of a record or a resource. One that is not read is
// blank.
type logFields []logField

// get is the text of the first attribute with this name, or "".
func (f logFields) get(name string) string {
	for _, one := range f {
		if one.name == name {
			return one.text
		}
	}
	return ""
}

// logField is one attribute: its name first, and its value only when the name is on
// the allowlist. Every one that is read is text.
type logField struct{ name, text string }

// UnmarshalJSON returns no error, because an odd attribute must not cost the records
// around it.
func (f *logField) UnmarshalJSON(raw []byte) error {
	if passedOver(raw) {
		return nil
	}
	var head struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &head) != nil || logAttributes[head.Key] == 0 {
		return nil
	}
	var body struct {
		Value struct {
			Text string `json:"stringValue"`
		} `json:"value"`
	}
	if json.Unmarshal(raw, &body) == nil && len(body.Value.Text) <= logAttributes[head.Key] {
		f.name, f.text = head.Key, body.Value.Text
	}
	return nil
}

// passedOver tells of most attributes that they are not read, from how the Collector
// writes one: its name first. Parsing each of them would take most of a run's time.
func passedOver(raw []byte) bool {
	rest, ok := bytes.CutPrefix(raw, []byte(`{"key":"`))
	if !ok {
		return false
	}
	name, _, _ := bytes.Cut(rest, []byte{'"'})
	return logAttributes[string(name)] == 0 && !bytes.ContainsRune(name, '\\')
}

// logRecord is what one log record of a coding agent says, of all that it holds.
type logRecord struct {
	product *signatures.Product
	at      nanos
	// person is the address the record itself gives for who uses the program, and given
	// the one on its resource, in lower case, or "".
	person, given string
	session       sessionID
	// machine is the key of the machine it runs on and host its name, or "".
	machine, host string
	setup
}

// sessionID tells the sessions of all programs apart. It is a hash, and the zero one
// is of a record that gives none.
type sessionID [16]byte

// readLogs gives the log records of coding agents in one line of a Collector's file.
// others is true when the line holds records of other programs, which are not read.
func readLogs(line []byte, b *signatures.Bundle) (records []logRecord, others bool) {
	var batch logBatch
	// A field of the wrong type costs that field only, and what was in it is not read.
	others = json.Unmarshal(line, &batch) != nil
	for _, r := range batch.Resources {
		resource := r.Resource.Attributes
		given := personIn(resource)
		machine, host := machineIn(resource, b)
		for _, s := range r.Scopes {
			for _, rec := range s.Records {
				a := rec.Attributes
				event := a.get(logEvent)
				from, ok := b.MatchLogRecord(s.Scope.Name, event)
				if !ok || event == "" {
					others = true
					continue
				}
				one := logRecord{product: from.Product, at: rec.Time, person: personIn(a), given: given, session: sessionIn(from.Product, a),
					machine: machine, host: host, setup: programs[from.Reader](from.Event, a)}
				if one.at == 0 {
					one.at = rec.Observed
				}
				records = append(records, one)
			}
		}
	}
	return records, others
}

// personIn is the address these attributes give for who uses the program. What the
// report does not take as an address names nobody.
func personIn(a logFields) string {
	for _, name := range []string{logEmail, logPerson} {
		if address := strings.ToLower(strings.TrimSpace(a.get(name))); address != "" && schema.ValidAddress(address) {
			return address
		}
	}
	return ""
}

func sessionIn(p *signatures.Product, a logFields) (id sessionID) {
	for _, name := range []string{logSession, logConversation} {
		if v := a.get(name); v != "" {
			sum := sha256.Sum256([]byte(p.ID + "\x00" + v))
			copy(id[:], sum[:])
			return id
		}
	}
	return id
}

var hardwareUUID = regexp.MustCompile(`^[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// machineIn gives the key and the name of the machine a program runs on, when its
// records give an id that other sources know a machine by. On a Mac that is the
// hardware's UUID. On Windows and Linux it is an id of the installed system, which
// they do not know, and a name alone is no proof that two machines are one. A record
// that does not say which system it is from can be from either.
func machineIn(resource logFields, b *signatures.Bundle) (key, name string) {
	if resource.get(logSystem) != "darwin" || !hardwareUUID.MatchString(resource.get(logHostID)) {
		return "", ""
	}
	if key = devicekit.UUIDKey(b, resource.get(logHostID)); key == "" {
		return "", ""
	}
	name, _ = devicekit.Name(resource.get(logHostName))
	return key, name
}
