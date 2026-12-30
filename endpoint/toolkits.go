package endpoint

import (
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file reads the policy toolkits the bundle knows in a coding agent.
// docs/endpoint.md says what counts as a control.

// pluginRoot is how the command lines of a plugin name its own folder.
const pluginRoot = "${CLAUDE_PLUGIN_ROOT}/"

// toolkitClient is how one policy toolkit runs in one client.
type toolkitClient struct {
	mechanism string
	*signatures.ToolkitClient
}

func (s *scanner) toolkitClients(p *signatures.Product) []toolkitClient {
	var out []toolkitClient
	for i := range s.bundle.PolicyToolkits {
		k := &s.bundle.PolicyToolkits[i]
		if c, ok := k.Client(p.ID); ok {
			out = append(out, toolkitClient{k.Mechanism, c})
		}
	}
	return out
}

// isToolkit reports whether a hook's program is a policy toolkit. Its hooks
// count as the toolkit's own mechanism, and only in a client whose toolkit
// policy the scan reads: elsewhere nothing shows that it blocks.
func (s *scanner) isToolkit(program string) bool {
	for _, k := range s.bundle.PolicyToolkits {
		if slices.ContainsFunc(k.Clients, func(c signatures.ToolkitClient) bool { return c.Program == program }) {
			return true
		}
	}
	return false
}

// toolkitEnv keeps, of the env of a settings document, only the variables
// that name a toolkit's policy file. The others can hold secrets.
func (s *scanner) toolkitEnv(p *signatures.Product, doc map[string]any) map[string]string {
	set, _ := doc["env"].(map[string]any)
	out := map[string]string{}
	for _, c := range s.toolkitClients(p) {
		if v, ok := set[c.PolicyEnv].(string); ok {
			out[c.PolicyEnv] = v
		}
	}
	return out
}

// pluginPrograms names the programs in the hooks of a plugin. A toolkit's own
// plugin runs the toolkit with scripts that its hooks name only by the
// plugin's folder.
func (s *scanner) pluginPrograms(p *signatures.Product, ip parts.InstalledPlugin) parts.ProgramFunc {
	named := s.programFunc()
	for _, c := range s.toolkitClients(p) {
		if c.Plugin != ip.Name+"@"+ip.Marketplace {
			continue
		}
		return func(command string) (string, bool) {
			if strings.Contains(command, pluginRoot) {
				return c.Program, false
			}
			return named(command)
		}
	}
	return named
}

// managedInForce is the managed settings source in force, or nil.
func managedInForce(all []claudeSrc, eff parts.Effective) *claudeSrc {
	for i := range all {
		src := &all[i].src
		if src.Scope == "managed" && src.ManagedSource == eff.ManagedFrom && src.Settings.HasPolicy {
			return &all[i]
		}
	}
	return nil
}

// pluginForced reports whether the managed settings in force turn a plugin on.
// The hooks of such a plugin run also where only managed hooks may, and where
// a person turned hooks off.
func pluginForced(all []claudeSrc, eff parts.Effective, id string) bool {
	m := managedInForce(all, eff)
	return m != nil && m.src.Settings.EnabledPlugins[id]
}

// toolkitControls adds the policy toolkits that the managed settings run in a
// client: with a hook of their own, or with a plugin they turn on. homes holds
// the settings sources of each home.
//
// One control stands for the client in every home of the machine, so the home
// where a toolkit does least decides. Where its plugin is missing there is no
// control, and where its policy only logs nothing is enforced.
func (s *scanner) toolkitControls(p *signatures.Product, machine []claudeSrc, homes [][]claudeSrc, eff parts.Effective, out *agentOut) {
	managed := managedInForce(machine, eff)
	if managed == nil || eff.HooksOff {
		return
	}
	for _, c := range s.toolkitClients(p) {
		held := slices.ContainsFunc(eff.ManagedHooks, func(h parts.Hook) bool {
			return h.Program == c.Program && canStop(p, h)
		})
		byPlugin := !held && managed.src.Settings.EnabledPlugins[c.Plugin]
		if !held && !byPlugin {
			continue
		}
		ctl := Control{Client: p.ID, Mechanism: c.mechanism, Target: agentKey(p), Evidence: managed.evidence, Strength: 2}
		for i := range homes {
			h := &s.homes[i]
			s.fs.Account(h.Account, h.Path)
			if byPlugin {
				if !s.usesClient(p, h) {
					continue
				}
				if held = pluginBlocks(p, c, h, out.parts); !held {
					break
				}
			}
			if file, logs := s.toolkitLogs(c, h, homes[i], eff); logs && !ctl.LogsOnly {
				ctl.Evidence, ctl.Strength, ctl.LogsOnly = file, 1, true
			}
		}
		if held {
			out.controls = append(out.controls, ctl)
		}
	}
}

// usesClient reports whether a client was used in a home: it keeps a folder of
// its own there. A folder that cannot be looked at counts.
func (s *scanner) usesClient(p *signatures.Product, h *Home) bool {
	for _, l := range s.layouts(p, "settings", "user") {
		file := s.homePath(*h, l.Path)
		if _, err := s.fs.Stat(file[:strings.LastIndexByte(file, '/')]); !fsMissing(err) {
			return true
		}
	}
	return false
}

// pluginBlocks reports whether a toolkit's plugin is installed in a home with
// a hook that can stop a call.
func pluginBlocks(p *signatures.Product, c toolkitClient, h *Home, found []Part) bool {
	installed, hooked := false, false
	for _, part := range found {
		if part.Home != h {
			continue
		}
		a := part.Attrs
		name, _ := a["name"].(string)
		market, _ := a["marketplace"].(string)
		event, _ := a["event"].(string)
		plugin, _, _ := strings.Cut(c.Plugin, "@")
		switch a["part_type"] {
		case "plugin":
			installed = installed || name+"@"+market == c.Plugin
		case "hook":
			hooked = hooked || a["plugin"] == plugin && a["program"] == c.Program && a["enabled"] != false &&
				slices.Contains(p.BlockingHookEvents, event)
		}
	}
	return installed && hooked
}

// toolkitLogs reports whether nothing shows that a toolkit blocks anything in
// a home, and the file that decides it: its policy only logs, is there and
// cannot be read, or is named by a path the scan does not open. With no policy
// file, or one that is broken, a toolkit uses its own policy, which blocks.
func (s *scanner) toolkitLogs(c toolkitClient, h *Home, all []claudeSrc, eff parts.Effective) (evidence string, logs bool) {
	file := s.homePath(*h, c.Policy)
	for _, m := range all {
		if m.src.Scope == "managed" && m.src.ManagedSource != eff.ManagedFrom {
			continue
		}
		v, ok := m.env[c.PolicyEnv]
		if !ok {
			continue
		}
		if v != "" {
			if !s.mayOpen(v, m.src.Scope, h) {
				return m.evidence, true
			}
			file = v
		}
		break
	}
	evidence = reportPath(file, h)
	data, st := s.readBytes(file, classConfig)
	switch st {
	case readMissing:
		return evidence, false
	case readFailed:
		return evidence, true
	}
	doc, st := s.parseJSONDoc(data)
	mode, _ := doc[c.ModeKey].(string)
	return evidence, st == readOK && slices.Contains(c.LogModes, mode)
}

// A policy file that settings name has a full path on this machine. Any other
// path can name another machine, and opening it would sign in there.
var (
	windowsPath = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	unixPath    = regexp.MustCompile(`^/[^/\\][^\\]*$`)
)

// mayOpen reports whether the scan opens a policy file that a settings source
// names. What a person's settings name has to be in that person's home, because
// the scan can have more rights than they do.
func (s *scanner) mayOpen(file, scope string, h *Home) bool {
	local := unixPath
	if s.env.OS == "windows" {
		local = windowsPath
	}
	return local.MatchString(file) && (scope == "managed" || insideDir(file, h.Path))
}
