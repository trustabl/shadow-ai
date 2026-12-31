package parts

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
	"github.com/trustabl/shadow-ai/endpoint/internal/tomlish"
	"github.com/trustabl/shadow-ai/endpoint/internal/yamlish"
)

// MCPServer is the declared identity of one MCP server. Package is the
// package a launcher runs, Host is the host of a remote server. Environment,
// headers and other arguments are never read.
type MCPServer struct{ Name, Launcher, Package, Host string }

// DecodeMCP decodes an MCP config by its declared format. An empty JSON file
// has no server in it, and is no damage: VS Code makes one by itself.
func DecodeMCP(data []byte, format string) (any, error) {
	if strings.HasPrefix(format, "json") && jsonc.Blank(data) {
		return nil, nil
	}
	switch format {
	case "json":
		var v any
		err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &v)
		return v, err
	case "jsonc":
		return jsonc.Decode(data)
	case "json5":
		return jsonc.Decode5(data)
	case "toml":
		return tomlish.Parse(data)
	case "yaml":
		return yamlish.Parse(data)
	}
	return nil, errors.New("unknown format")
}

// MCPServers finds the servers in a decoded document. key is a dotted path in
// which "*" matches any key. When the last segment is "*", each match is one
// server named by its key; otherwise the node is a map of servers by name, or
// a list of servers named by their "name". With types, only an entry whose
// "type" is one of them is a server. whole says whether those are all that stand
// there. They are not when something there has another form, such as an entry of
// no name.
func MCPServers(doc any, key string, types ...string) (servers []MCPServer, whole bool) {
	if key == "" {
		return nil, true
	}
	segs := strings.Split(key, ".")
	byKey := segs[len(segs)-1] == "*"
	if byKey {
		segs = segs[:len(segs)-1]
	}
	nodes, whole := walk(doc, segs)
	add := func(name string, named bool, entry any) {
		d := asMap(entry)
		switch {
		case len(types) > 0 && !slices.Contains(types, str(d["type"])):
		case d == nil || !named:
			whole = false
		default:
			servers = append(servers, ServerFrom(name, d))
		}
	}
	for _, node := range nodes {
		list, isList := node.([]any)
		switch m := asMap(node); {
		case m != nil:
			for _, name := range sortedKeys(m) {
				add(name, true, m[name])
			}
		case isList && !byKey:
			for _, e := range list {
				name, named := asMap(e)["name"].(string)
				add(name, named, e)
			}
		case !none(node):
			whole = false
		}
	}
	return servers, whole
}

// PluginServers is MCPServers for the server file of a plugin, which may leave
// out the key and hold the servers by name. In such a file an entry is a server
// only when it says what to start or where to connect.
func PluginServers(doc any, key string) (servers []MCPServer, whole bool) {
	top := asMap(doc)
	if _, ok := top[key]; ok || top == nil {
		return MCPServers(doc, key)
	}
	whole = true
	for _, name := range sortedKeys(top) {
		decl := asMap(top[name])
		cmd, _ := commandOf(decl)
		switch {
		case strings.HasPrefix(name, "$"): // $schema, $comment
		case cmd != "" || slices.ContainsFunc(addressKeys, func(k string) bool { return str(decl[k]) != "" }):
			servers = append(servers, ServerFrom(name, decl))
		default:
			whole = false
		}
	}
	return servers, whole
}

// none reports whether nothing stands at a key. The YAML reader gives a null as
// it is written.
func none(node any) bool {
	return node == nil || slices.Contains([]any{"", "~", "null", "Null", "NULL"}, node)
}

// walk returns the nodes at a path. A file may write the path as nested names
// or, as editor settings do, as one name with the dots in it. whole is false
// when something on the way holds no names.
func walk(node any, segs []string) (nodes []any, whole bool) {
	if len(segs) == 0 {
		return []any{node}, true
	}
	m := asMap(node)
	whole = m != nil || none(node)
	next := func(child any, segs []string) {
		more, all := walk(child, segs)
		nodes, whole = append(nodes, more...), whole && all
	}
	if segs[0] == "*" {
		for _, k := range sortedKeys(m) {
			next(m[k], segs[1:])
		}
		return nodes, whole
	}
	for i := 1; i <= len(segs) && segs[i-1] != "*"; i++ {
		if child, ok := m[strings.Join(segs[:i], ".")]; ok {
			next(child, segs[i:])
		}
	}
	return nodes, whole
}

// addressKeys are the names that clients give the address of a remote server.
var addressKeys = []string{"url", "serverUrl", "httpUrl", "uri"}

var (
	pkgRe      = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9._/-]{0,200}(:[A-Za-z0-9._-]{1,128})?$`)
	launcherRe = regexp.MustCompile(`^[a-z0-9._+-]{1,64}$`)
)

var dockerValueFlags = map[string]bool{
	"-e": true, "--env": true, "-v": true, "--volume": true, "--name": true,
	"--network": true, "-p": true, "--publish": true, "--mount": true,
	"-w": true, "--workdir": true, "-u": true, "--user": true,
	"--entrypoint": true, "--platform": true, "--env-file": true,
}

var packageValueFlags = map[string]bool{"-p": true, "--package": true, "--from": true}

// ServerFrom reads one server declaration.
func ServerFrom(name string, decl map[string]any) MCPServer {
	s := MCPServer{Name: name}
	cmd, args := commandOf(decl)
	if cmd != "" {
		base := cmd
		if i := strings.LastIndexAny(base, `/\`); i >= 0 {
			base = base[i+1:]
		}
		base = strings.ToLower(base)
		for _, suf := range []string{".cmd", ".exe"} {
			base = strings.TrimSuffix(base, suf)
		}
		if launcherRe.MatchString(base) {
			s.Launcher = base
		}
		s.Package = launchedPackage(base, args)
	}
	for _, k := range addressKeys {
		if h := hostOf(str(decl[k])); h != "" {
			s.Host = h
			break
		}
	}
	return s
}

// commandOf returns the program a declaration starts, and its arguments. Some
// clients write both as one list, and one names the program "cmd".
func commandOf(decl map[string]any) (string, []string) {
	for _, k := range []string{"command", "cmd"} {
		words := stringList(decl[k])
		if c := str(decl[k]); c != "" {
			words = []string{c}
		}
		if len(words) > 0 {
			return strings.TrimSpace(words[0]), append(words[1:], stringList(decl["args"])...)
		}
	}
	return "", nil
}

func launchedPackage(launcher string, args []string) string {
	var pkg string
	switch launcher {
	case "npx":
		pkg = firstOperand(args, packageValueFlags, false)
		pkg = stripVersion(pkg)
	case "uvx":
		pkg = firstOperand(args, packageValueFlags, true)
		pkg = stripVersion(pkg)
	case "pipx":
		pkg = firstOperand(afterWord(args, "run"), packageValueFlags, false)
		pkg = stripVersion(pkg)
	case "docker":
		pkg = firstOperand(afterWord(args, "run"), dockerValueFlags, false)
		if i := strings.Index(pkg, "@"); i >= 0 {
			pkg = pkg[:i]
		}
	default:
		return ""
	}
	if !pkgRe.MatchString(pkg) {
		return ""
	}
	return pkg
}

// afterWord returns the arguments after the first one equal to word, or nil.
func afterWord(args []string, word string) []string {
	for i, a := range args {
		if a == word {
			return args[i+1:]
		}
	}
	return nil
}

// firstOperand returns the first argument that is not a flag, skipping the
// value of each flag in skip. With fromIsPackage, the value of --from is the
// package.
func firstOperand(args []string, skip map[string]bool, fromIsPackage bool) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if fromIsPackage {
			if a == "--from" && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(a, "--from=") {
				return strings.TrimPrefix(a, "--from=")
			}
		}
		if strings.HasPrefix(a, "-") {
			if skip[a] {
				i++
			}
			continue
		}
		return a
	}
	return ""
}

// stripVersion cuts a version off a package spec: "pkg@1.2",
// "@scope/pkg@1.2" and "pkg==1.2".
func stripVersion(p string) string {
	if i := strings.Index(p, "=="); i >= 0 {
		p = p[:i]
	}
	if i := strings.LastIndex(p, "@"); i > 0 {
		p = p[:i]
	}
	return p
}
