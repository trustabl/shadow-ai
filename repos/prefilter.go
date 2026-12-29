package repos

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/signatures"
)

// manifestKind returns the package ecosystem a file path is a manifest of
// (npm, pypi, go, maven or nuget), or "" when it is not one.
func manifestKind(p string) string {
	base := path.Base(p)
	lower := strings.ToLower(base)
	switch lower {
	case "package.json":
		return "npm"
	case "pyproject.toml", "pipfile", "setup.py", "setup.cfg":
		return "pypi"
	case "go.mod":
		return "go"
	case "pom.xml", "libs.versions.toml":
		return "maven"
	case "directory.packages.props", "packages.config":
		return "nuget"
	}
	if strings.HasSuffix(lower, ".txt") || strings.HasSuffix(lower, ".in") {
		if strings.HasPrefix(lower, "requirements") || strings.ToLower(path.Base(path.Dir(p))) == "requirements" {
			return "pypi"
		}
		return ""
	}
	for _, s := range []string{".gradle", ".gradle.kts"} {
		if strings.HasSuffix(lower, s) {
			return "maven"
		}
	}
	for _, s := range []string{".csproj", ".fsproj", ".vbproj"} {
		if strings.HasSuffix(lower, s) {
			return "nuget"
		}
	}
	return ""
}

var (
	pfJSONKey    = regexp.MustCompile(`"(@?[a-z0-9][a-z0-9._/-]*)"\s*:`)
	pfLeadName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)
	pfQuoted     = regexp.MustCompile(`"([^"\n]*)"|'([^'\n]*)'`)
	pfLineKey    = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9][A-Za-z0-9._-]*)\s*=`)
	pfGoModule   = regexp.MustCompile(`(?m)([a-z0-9.-]+\.[a-z]{2,}/\S+)\s+v\d`)
	pfGradle     = regexp.MustCompile(`["']([A-Za-z0-9_.-]+):([A-Za-z0-9_.-]+)(?::[^"'\s]*)?["']`)
	pfNuGetRef   = regexp.MustCompile(`(?i)<(?:PackageReference|PackageVersion)\b[^>]*\bInclude\s*=\s*"([^"]+)"`)
	pfNuGetCfg   = regexp.MustCompile(`(?i)<package\b[^>]*\bid\s*=\s*"([^"]+)"`)
	pfUses       = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9-]*(?:[/\\]+[A-Za-z0-9_.-]+)+[/\\]*@`)
	pfVendorDirs = map[string]bool{
		"node_modules": true, "vendor": true, "third_party": true, "site-packages": true,
		"bower_components": true, ".venv": true, "venv": true,
	}
)

// manifestNames returns the package names a manifest lists, sorted and
// distinct. It is generous: a false name only costs a clone.
func manifestNames(p string, data []byte) []string {
	set := map[string]bool{}
	add := func(s string) {
		if s != "" {
			set[s] = true
		}
	}
	text := string(data)
	switch manifestKind(p) {
	case "npm":
		var doc map[string]json.RawMessage
		parsed := json.Unmarshal(data, &doc) == nil
		if parsed {
			for _, k := range []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
				var deps map[string]json.RawMessage
				if json.Unmarshal(doc[k], &deps) == nil {
					for n := range deps {
						add(n)
					}
				}
			}
		} else {
			for _, m := range pfJSONKey.FindAllStringSubmatch(text, -1) {
				add(m[1])
			}
		}
	case "pypi":
		if ext := strings.ToLower(path.Ext(p)); ext == ".txt" || ext == ".in" {
			for _, line := range strings.Split(text, "\n") {
				if i := strings.Index(line, " #"); i >= 0 {
					line = line[:i]
				}
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "-") || strings.HasPrefix(line, "#") || strings.Contains(line, "://") {
					continue
				}
				add(pfLeadName.FindString(line))
			}
			break
		}
		for _, m := range pfQuoted.FindAllStringSubmatch(text, -1) {
			add(pfLeadName.FindString(strings.TrimSpace(m[1] + m[2])))
		}
		for _, m := range pfLineKey.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
		if strings.EqualFold(path.Base(p), "setup.cfg") {
			// A list value runs over indented lines, one requirement each.
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
					add(pfLeadName.FindString(strings.TrimSpace(line)))
				}
			}
		}
	case "go":
		for _, m := range pfGoModule.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
	case "maven":
		if strings.EqualFold(path.Base(p), "pom.xml") {
			for _, n := range pfPomNames(data) {
				add(n)
			}
			break
		}
		for _, m := range pfGradle.FindAllStringSubmatch(text, -1) {
			add(m[1] + ":" + m[2])
		}
	case "nuget":
		for _, m := range pfNuGetRef.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
		for _, m := range pfNuGetCfg.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// pfPomNames walks a pom.xml and returns group:artifact for each dependency.
func pfPomNames(data []byte) []string {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	dec.Strict = false
	var out []string
	var stack []string
	var group, artifact string
	for {
		tok, err := dec.Token()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return out
			}
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if t.Name.Local == "dependency" {
				group, artifact = "", ""
			}
		case xml.CharData:
			n := len(stack)
			if n >= 2 && stack[n-2] == "dependency" {
				switch stack[n-1] {
				case "groupId":
					group += strings.TrimSpace(string(t))
				case "artifactId":
					artifact += strings.TrimSpace(string(t))
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dependency" && group != "" && artifact != "" {
				out = append(out, group+":"+artifact)
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

// markers returns the repo-relative path patterns that say a repo holds agent
// files, sorted and distinct: a few fixed folders and agent cards, plus every
// project and local path the bundle holds. A nil bundle gives only the fixed
// list.
func markers(b *signatures.Bundle) []string {
	set := map[string]bool{
		".claude": true, ".codex": true, ".gemini": true,
		".well-known/agent.json": true, ".well-known/agent-card.json": true,
		"agent-card.json": true,
	}
	ok := func(p string) bool {
		return p != "" && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "%")
	}
	if b != nil {
		for _, pr := range b.Products {
			for _, l := range pr.Layouts {
				if (l.Scope == "project" || l.Scope == "local") && ok(l.Path) {
					set[l.Path] = true
				}
			}
		}
		for _, c := range b.MCPConfigs {
			if c.Scope == "project" && ok(c.Path) {
				set[c.Path] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// pfVendored reports whether a path sits inside a vendored folder.
func pfVendored(segs []string) bool {
	for _, s := range segs {
		if pfVendorDirs[s] {
			return true
		}
	}
	return false
}

// hasMarker returns the first marker, in marker order, that a path matches.
func hasMarker(paths, marks []string) (string, bool) {
	split := make([][]string, 0, len(paths))
	for _, p := range paths {
		segs := strings.Split(strings.Trim(p, "/"), "/")
		if !pfVendored(segs) {
			split = append(split, segs)
		}
	}
	for _, m := range marks {
		folder := !strings.Contains(m, "/") && !strings.Contains(m[1:], ".")
		k := strings.Count(m, "/") + 1
		for _, segs := range split {
			if folder {
				for _, s := range segs {
					if s == m {
						return m, true
					}
				}
				continue
			}
			if len(segs) < k {
				continue
			}
			if hit, err := path.Match(m, strings.Join(segs[len(segs)-k:], "/")); err == nil && hit {
				return m, true
			}
		}
	}
	return "", false
}

// pickManifests returns the manifest paths outside vendored folders, the
// shallowest first, then by path.
func pickManifests(paths []string) []string {
	var out []string
	for _, p := range paths {
		if manifestKind(p) == "" || pfVendored(strings.Split(p, "/")) {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := strings.Count(out[i], "/"), strings.Count(out[j], "/")
		if di != dj {
			return di < dj
		}
		return out[i] < out[j]
	})
	return out
}

// pickWorkflows returns the paths of the repo's GitHub Actions workflow files.
// GitHub reads no folder below .github/workflows.
func pickWorkflows(paths []string) []string {
	var out []string
	for _, p := range paths {
		dir, base := path.Split(p)
		if dir == ".github/workflows/" && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml")) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// agentIn returns why a manifest or a workflow file says that its repo holds an
// agent: framework:<id> or workflow:<id>. It is generous. Of a workflow it does
// not read the YAML, so an action named in a comment counts too: that only costs
// a clone.
func agentIn(p string, data []byte, b *signatures.Bundle) (why string, ok bool) {
	eco := manifestKind(p)
	if eco == "" {
		for _, uses := range pfUses.FindAll(data, -1) {
			if m, ok := b.MatchAction(string(uses)); ok {
				return "workflow:" + m.Agent.ID, true
			}
		}
		return "", false
	}
	for _, n := range manifestNames(p, data) {
		if f, ok := b.FrameworkByPackage(eco, n); ok {
			return "framework:" + f.ID, true
		}
	}
	return "", false
}

// verdict is the pre-filter's answer for one repo.
type verdict struct {
	// Candidate says the repo should be cloned and scanned.
	Candidate bool
	// Why is framework:<id>, workflow:<id>, marker:<pattern>, cut, many, unread,
	// nobundle or none.
	Why string
}

// prefilter decides from a repo's file paths, manifests and workflow files
// whether it is worth cloning. Missing data never drops a repo: it makes it a candidate. It
// returns an error only for a failure that stops the whole pass.
func prefilter(ctx context.Context, paths []string, complete bool, read func(ctx context.Context, p string) ([]byte, error), b *signatures.Bundle) (verdict, error) {
	if m, ok := hasMarker(paths, markers(b)); ok {
		return verdict{true, "marker:" + m}, nil
	}
	if b == nil {
		// Without the bundle most markers and every framework are unknown.
		return verdict{true, "nobundle"}, nil
	}
	if !complete {
		return verdict{true, "cut"}, nil
	}
	manifests, workflows := pickManifests(paths), pickWorkflows(paths)
	if len(manifests) > maxManifests || len(workflows) > maxWorkflows {
		return verdict{true, "many"}, nil
	}
	unread := false
	for _, p := range slices.Concat(manifests, workflows) {
		data, err := read(ctx, p)
		if err != nil {
			if fatal(err) {
				return verdict{}, err
			}
			unread = true
			continue
		}
		if why, ok := agentIn(p, data, b); ok {
			return verdict{true, why}, nil
		}
	}
	if unread {
		return verdict{true, "unread"}, nil
	}
	return verdict{false, "none"}, nil
}

// fatal reports whether an error should stop the whole pass: a spent budget,
// a cancelled or expired context, a refused credential or a rate limit.
func fatal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, connector.ErrBudgetSpent) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if p := connector.ProblemOf(err); p != nil {
		return p.Code == connector.CodeCredentialRefused || p.Code == connector.CodeRateLimited
	}
	return false
}
