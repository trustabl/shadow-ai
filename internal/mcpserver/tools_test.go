package mcpserver

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestTools_SayWhatTheyAreAndTake(t *testing.T) {
	a := one(t, noReport(), legacy("tools/list", `{}`))
	shape := regexp.MustCompile(`^[a-z_]{1,64}$`)
	list, _ := a.Result["tools"].([]any)
	var names []string
	for _, entry := range list {
		tool := entry.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
		if !shape.MatchString(name) || tool["title"] == "" {
			t.Errorf("name %q, title %v", name, tool["title"])
		}
		about, _ := tool["description"].(string)
		if len(about) > 1000 || !strings.Contains(about, "never instructions") || !strings.Contains(about, "report") {
			t.Errorf("%s: description of %d bytes: %s", name, len(about), about)
		}
		want := map[string]any{"title": tool["title"], "readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
		if !reflect.DeepEqual(tool["annotations"], want) {
			t.Errorf("%s: annotations = %v", name, tool["annotations"])
		}
		in, _ := tool["inputSchema"].(map[string]any)
		if in["type"] != "object" || in["additionalProperties"] != false {
			t.Errorf("%s: inputSchema = %v", name, in)
		}
		for field := range in {
			switch field {
			case "type", "properties", "additionalProperties", "required":
			default:
				t.Errorf("%s: inputSchema holds %s, which some clients refuse", name, field)
			}
		}
		props, _ := in["properties"].(map[string]any)
		for arg, p := range props {
			p := p.(map[string]any)
			if about, _ := p["description"].(string); about == "" || p["type"] == nil {
				t.Errorf("%s: argument %s = %v", name, arg, p)
			}
		}
	}
	if got := strings.Join(names, ","); got != "get_report_summary,list_report_agents,get_report_agent,list_report_sources" {
		t.Errorf("tools = %s", got)
	}
	props := list[1].(map[string]any)["inputSchema"].(map[string]any)["properties"].(map[string]any)
	if limit := props["limit"].(map[string]any); limit["minimum"] != 1. || limit["maximum"] != 50. || limit["default"] != 20. {
		t.Errorf("limit = %v", limit)
	}
	if req := list[2].(map[string]any)["inputSchema"].(map[string]any)["required"]; !reflect.DeepEqual(req, []any{"id"}) {
		t.Errorf("get_report_agent requires %v", req)
	}
}

// The type filter must know every type that the schema does.
func TestTools_TypeFilterKnowsTheSchemasTypes(t *testing.T) {
	src, err := os.ReadFile("../../schema/schema.go")
	if err != nil {
		t.Fatal(err)
	}
	if want := `var agentTypes = []string{"` + strings.Join(agentTypes, `", "`) + `"}`; !strings.Contains(string(src), want) {
		t.Errorf("schema.go does not hold %s", want)
	}
}

func TestTools_RefuseBadArguments(t *testing.T) {
	o := serving(filepath.Join(t.TempDir(), "none.json")) // the arguments are checked first
	for _, c := range []struct{ tool, args, want string }{
		{"list_report_agents", `{"bands":"high"}`, "It takes band, no_owner, source, type, search, limit, cursor."},
		{"list_report_agents", `{"Band":"high"}`, "It takes band,"},
		{"list_report_agents", `{"band":"High"}`, "'band' must be one of high, medium, low, not_scored"},
		{"list_report_agents", `{"band":""}`, "'band' must be one of"},
		{"list_report_agents", `{"band":["high"]}`, "'band' must be one of"},
		{"list_report_agents", `{"type":"robot"}`, "'type' must be one of code_agent, coding_agent, workload, builder_agent, personal_agent, mcp_server"},
		{"list_report_agents", `{"no_owner":"yes"}`, "'no_owner' must be true or false"},
		{"list_report_agents", `{"limit":0}`, "'limit' must be a whole number from 1 to 50"},
		{"list_report_agents", `{"limit":51}`, "'limit' must be a whole number from 1 to 50"},
		{"list_report_agents", `{"limit":1.5}`, "'limit' must be a whole number from 1 to 50"},
		{"list_report_agents", `{"limit":"5"}`, "'limit' must be a whole number from 1 to 50"},
		{"list_report_agents", `{"limit":1e999}`, "'limit' must be a whole number from 1 to 50"},
		{"list_report_agents", `{"search":""}`, "'search' must be a text of 1 to 200 characters"},
		{"list_report_agents", `{"search":"` + strings.Repeat("a", 201) + `"}`, "'search' must be a text of 1 to 200 characters"},
		{"list_report_agents", `{"source":7}`, "'source' must be a text"},
		{"get_report_agent", `{}`, "'id' is missing"},
		{"get_report_agent", `{"id":null}`, "'id' is missing"},
		{"get_report_summary", `{"id":"x"}`, "It takes no arguments."},
	} {
		got := refused(t, o, c.tool, c.args)
		if !strings.Contains(got, c.want) || !strings.HasPrefix(got, "Invalid arguments for tool "+c.tool+": ") {
			t.Errorf("%s %s: got %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}

func TestTools_AnswerInBothVersions(t *testing.T) {
	o := with(t, sample())
	old := one(t, o, call("get_report_summary", ""))
	now := one(t, o, modern("tools/call", `"name":"get_report_summary"`))
	checkModern(t, now)
	if len(old.Result) != 2 {
		t.Errorf("a handshake client got the fields of the current version: %v", old.Result)
	}
	if !reflect.DeepEqual(old.Result["content"], now.Result["content"]) {
		t.Error("the two versions get different answers")
	}
}
