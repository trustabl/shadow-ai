package e2e

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// dialSites is every place in the command that can open a connection, look
// up a name, listen or start a program, with why the guard (guard_test.go)
// covers it or why it is outside the guard. A site is a file, the function
// it is in and the name it uses.
var dialSites = map[string]string{
	"connector/client.go sharedTransport net/http.DefaultTransport": "the connectors' shared transport is made on " +
		"first use from http.DefaultTransport, which the guard has replaced by then",
	"connector/client.go baseTransport net/http.Transport": "copies the transport it is given: the guard's",
	"connector/client.go baseTransport net.Dialer": "used only when http.DefaultTransport is not a transport, " +
		"and the guard's is one",
	"connector/client.go Client.newHTTP net/http.Client": "every connector's client, on a copy of the shared " +
		"transport or on the transport the options give",
	"connectors/a2acards/a2acards.go dialer net.Dialer": "the A2A reader's own dialer, which uses no proxy: the " +
		"trace hook sees its lookups and connections, and the guard's resolver answers its lookups",
	"report/push.go newPusher net/http.DefaultTransport": "the push copies http.DefaultTransport when it starts, " +
		"after the guard replaced it",
	"report/push.go newPusher net/http.Transport": "copies that transport, or makes one if it is not a transport",
	"report/push.go newPusher net/http.Client":    "the push's client, on that copy",
	"code/analyzer.go locateAnalyzer os/exec.CommandContext": "starts the Analyzer to ask its version. A program " +
		"is outside the guard; the e2e runs start this test binary as the Analyzer",
	"code/analyzer.go analyzer.scan os/exec.CommandContext": "starts the Analyzer with --no-rules-update. A " +
		"program is outside the guard; the e2e runs start this test binary as the Analyzer",
	"internal/localgit/localgit.go Repo.Command os/exec.CommandContext": "starts git on the objects of a local " +
		"repo and never on its settings, so git knows no remote and starts no program a repo names",
	"detect/run.go runProgram os/exec.CommandContext": "starts a program detection asks about. A program is " +
		"outside the guard; the e2e runs give detection a stand-in machine that answers for its programs",
	"detect/keyring_lock_darwin.go keychainLocked os/exec.CommandContext": "asks two programs of macOS whether the " +
		"keychain is locked. A program is outside the guard; the e2e runs have a keychain of their own",
	"repos/git.go gitCloner.checkVersion os/exec.CommandContext": "starts git to ask its version",
	"repos/git.go gitCloner.clone os/exec.CommandContext": "starts git to clone a repo a repo connector " +
		"lists. A program is outside the guard, and the fixture org connects no repo connector",
}

// TestDialSites lists the places in the command that can reach the network
// or start a program, so a new one is looked at before it ships. The guard
// sees what goes through http.DefaultTransport, the default resolver and a
// connector's own context. A new place could go around all three: this test
// fails until someone checks that the guard covers it, or says why it need
// not, in dialSites.
func TestDialSites(t *testing.T) {
	root := filepath.Dir(home)
	got := map[string]bool{}
	for _, dir := range commandPackages(t, root, "cmd/trustabl-discover") {
		for _, f := range goFiles(t, filepath.Join(root, filepath.FromSlash(dir))) {
			for _, s := range sitesIn(t, f) {
				got[path.Join(dir, filepath.Base(f))+" "+s] = true
			}
		}
	}
	for _, s := range slices.Sorted(maps.Keys(got)) {
		if _, ok := dialSites[s]; !ok {
			t.Errorf("a new place that can reach the network or start a program: %s\n"+
				"Check that the guard in guard_test.go sees what it does, then list it in dialSites with the reason.", s)
		}
	}
	for _, s := range slices.Sorted(maps.Keys(dialSites)) {
		if !got[s] {
			t.Errorf("dialSites lists %s, which the command no longer has: take it out", s)
		}
	}
}

// watched are the names, by package, that can reach the network or start a
// program. A use of any of them is a site.
var watched = map[string][]string{
	"net": {"Dial", "DialTimeout", "DialIP", "DialTCP", "DialUDP", "DialUnix", "Dialer",
		"Listen", "ListenPacket", "ListenIP", "ListenTCP", "ListenUDP", "ListenUnix", "ListenUnixgram",
		"ListenMulticastUDP", "FileConn", "FileListener", "FilePacketConn", "Resolver", "DefaultResolver",
		"LookupAddr", "LookupCNAME", "LookupHost", "LookupIP", "LookupMX", "LookupNS", "LookupPort",
		"LookupSRV", "LookupTXT"},
	"net/http": {"Client", "DefaultClient", "Transport", "DefaultTransport", "Get", "Head", "Post",
		"PostForm", "Server", "Serve", "ServeTLS", "ListenAndServe", "ListenAndServeTLS"},
	"net/http/httputil": {"NewClientConn", "NewProxyClientConn", "NewSingleHostReverseProxy", "ReverseProxy"},
	"net/rpc":           {"Dial", "DialHTTP", "DialHTTPPath"},
	"net/smtp":          {"Dial", "SendMail"},
	"net/textproto":     {"Dial"},
	"crypto/tls":        {"Dial", "DialWithDialer", "Dialer", "Listen"},
	"os":                {"StartProcess"},
	"os/exec":           {"Cmd", "Command", "CommandContext"},
	"plugin":            {"Open"},
	"syscall":           {"Connect", "Exec", "ForkExec", "Socket", "StartProcess"},
}

// module is this module's path, which its own imports start with.
const module = "github.com/trustabl/shadow-ai"

// commandPackages are the packages of this module that the command at dir
// is built from, as folders under root with slashes, for every operating
// system: build constraints are not read.
func commandPackages(t *testing.T, root, dir string) []string {
	t.Helper()
	seen := map[string]bool{dir: true}
	queue := []string{dir}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		fset := token.NewFileSet()
		for _, f := range goFiles(t, filepath.Join(root, filepath.FromSlash(d))) {
			file, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				rel, ok := strings.CutPrefix(p, module+"/")
				if ok && !seen[rel] {
					seen[rel] = true
					queue = append(queue, rel)
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// goFiles are the Go files of the package in dir, without its tests.
func goFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// sitesIn are the sites in one file, as the function they are in and the
// name they use, such as "Client.WithDialer net/http.Client".
func sitesIn(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{} // the name a file gives a watched package, to its path
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if _, ok := watched[p]; !ok {
			continue
		}
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." {
			t.Errorf("%s imports %s with a dot, which hides its uses from this test", file, p)
		}
		names[name] = p
	}
	if len(names) == 0 {
		return nil
	}
	var out []string
	for _, decl := range f.Decls {
		where := "package-level"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			where = funcName(fn)
		}
		out = append(out, usesIn(decl, where, names)...)
	}
	return out
}

// usesIn are the uses of a watched name under n, each as where it is and the
// name. A name in a type alone, of a field, a parameter, a result or a
// variable, makes no connection and is not one.
func usesIn(n ast.Node, where string, names map[string]string) []string {
	var out []string
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FieldList:
			return false
		case *ast.ValueSpec:
			for _, v := range n.Values {
				out = append(out, usesIn(v, where, names)...)
			}
			return false
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok {
				if p, ok := names[id.Name]; ok && slices.Contains(watched[p], n.Sel.Name) {
					out = append(out, where+" "+p+"."+n.Sel.Name)
				}
			}
		}
		return true
	})
	return out
}

// funcName is a function's name, with its receiver's type for a method.
func funcName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if idx, ok := typ.(*ast.IndexExpr); ok {
		typ = idx.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}
