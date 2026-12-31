package repos

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

func gitSecretToken() string { return "gh" + "p_" + strings.Repeat("A1b2", 9) }

// gitNewDir makes a clone folder in its own work folder.
func gitNewDir(t *testing.T) *cloneDir {
	t.Helper()
	return gitNewDirIn(t, t.TempDir())
}

func gitNewDirIn(t *testing.T, workDir string) *cloneDir {
	t.Helper()
	d, err := newCloneDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.remove() })
	return d
}

func gitHTTPCloner() *gitCloner { return &gitCloner{allow: map[string]bool{"http": true}} }

func gitWantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ce *cloneError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a cloneError", err)
	}
	if ce.Code != code {
		t.Fatalf("code = %q, want %q", ce.Code, code)
	}
}

func TestCloneArgs_EverySwitch(t *testing.T) {
	root := filepath.Join(os.TempDir(), "trustabl-discover-clone-x")
	d := &cloneDir{root: root, repo: filepath.Join(root, "repo"), parent: os.TempDir()}
	got := cloneArgs(d, "https://github.com/acme/app.git")
	want := []string{
		"-c", "credential.helper=",
		"-c", "http.followRedirects=false",
		"-c", "core.hooksPath=" + filepath.Join(root, "hooks"),
		"-c", "core.symlinks=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.protectNTFS=true",
		"-c", "core.protectHFS=true",
		"-c", "core.longpaths=true",
		"-c", "submodule.recurse=false",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "filter.lfs.required=false",
		"clone", "--depth", "1", "--single-branch", "--no-tags",
		"--no-recurse-submodules",
		"--template=" + filepath.Join(root, "template"),
		"--", "https://github.com/acme/app.git",
		filepath.Join(root, "repo"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("args =\n%q\nwant\n%q", got, want)
	}
}

func TestCloneEnv_AllowListOnly(t *testing.T) {
	root := filepath.Join(os.TempDir(), "trustabl-discover-clone-x")
	parent := os.TempDir()
	d := &cloneDir{root: root, repo: filepath.Join(root, "repo"), parent: parent}
	machine := map[string]string{
		"PATH":                  "/usr/bin",
		"HTTPS_PROXY":           "http://proxy.corp.test:3128",
		"ALL_PROXY":             "socks5://proxy.corp.test:1080",
		"SSL_CERT_FILE":         "/etc/ca.pem",
		"GIT_SSL_CAINFO":        "/etc/corp-ca.pem",
		"GIT_SSL_CAPATH":        "/etc/corp-ca",
		"GIT_SSL_NO_VERIFY":     "1",
		"GIT_CONFIG_GLOBAL":     "/home/dana/.gitconfig",
		"GIT_CONFIG_PARAMETERS": "'core.hooksPath'='/x'",
		"GIT_TRACE_CURL":        "/tmp/trace",
		"GIT_DIR":               "/elsewhere",
		"HOME":                  "/home/dana",
		"XDG_CONFIG_HOME":       "/home/dana/.config",
	}
	lookup := func(k string) (string, bool) { v, ok := machine[k]; return v, ok }
	tmp := os.TempDir()
	base := []string{
		"PATH=/usr/bin",
		"HOME=" + filepath.Join(root, "home"),
		"TMPDIR=" + tmp, "TEMP=" + tmp, "TMP=" + tmp,
		"LANG=C", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=", "SSH_ASKPASS=",
		"GCM_INTERACTIVE=never",
		"GIT_ALLOW_PROTOCOL=https",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_LFS_SKIP_SMUDGE=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_CEILING_DIRECTORIES=" + parent,
		"HTTPS_PROXY=http://proxy.corp.test:3128",
		"ALL_PROXY=socks5://proxy.corp.test:1080",
		"SSL_CERT_FILE=/etc/ca.pem",
		"GIT_SSL_CAINFO=/etc/corp-ca.pem",
		"GIT_SSL_CAPATH=/etc/corp-ca",
	}
	same := func(got, want []string) {
		t.Helper()
		g, w := slices.Clone(got), slices.Clone(want)
		slices.Sort(g)
		slices.Sort(w)
		if !slices.Equal(g, w) {
			t.Fatalf("env =\n%q\nwant\n%q", g, w)
		}
	}
	if slices.ContainsFunc(cloneEnv(d, "https", "", lookup), func(kv string) bool { return strings.HasPrefix(kv, "GIT_SSL_NO_VERIFY") }) {
		t.Fatal("GIT_SSL_NO_VERIFY was passed on")
	}
	same(cloneEnv(d, "https", "", lookup), base)
	withAuth := append(slices.Clone(base),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Bearer abc",
	)
	same(cloneEnv(d, "https", "Bearer abc", lookup), withAuth)
}

func TestClassify(t *testing.T) {
	cases := []struct{ stderr, want string }{
		{"fatal: Authentication failed for 'https://host/x.git/'", "refused"},
		{"fatal: unable to access 'https://host/x.git/': The requested URL returned error: 401", "refused"},
		{"fatal: unable to access 'https://host/x.git/': The requested URL returned error: 403", "refused"},
		{"fatal: unable to access 'https://host/x.git/': The requested URL returned error: 404", "not_found"},
		{"fatal: unable to access 'https://host/x.git/': The requested URL returned error: 301", "redirect_refused"},
		{"fatal: repository 'https://host/x.git/' not found", "not_found"},
		{"fatal: unable to update url base from redirection:", "redirect_refused"},
		{"fatal: unable to access 'https://x/': Could not resolve host: x", "unreachable"},
		{"fatal: unable to access 'http://127.0.0.1:1/': Failed to connect to 127.0.0.1 port 1", "unreachable"},
		{"fatal: transport 'file' not allowed", "protocol_refused"},
		{"fatal: something unexpected", "failed"},
		{"", "failed"},
	}
	for _, c := range cases {
		if got := classify(c.stderr); got != c.want {
			t.Errorf("classify(%q) = %q, want %q", c.stderr, got, c.want)
		}
	}
}

func TestClone_RefusesURL(t *testing.T) {
	for _, raw := range []string{
		"ftp://host/x.git",
		"https://user:pw@host/x.git",
		"https://host/x.git?q=1",
		"https://host/x.git#frag",
		"http://host/x.git",
		"file:///tmp/x",
		"https:///x.git",
		"/tmp/x",
		"-c core.hooksPath=/x",
	} {
		var calls atomic.Int32
		g := &gitCloner{git: os.Args[0], run: func(*exec.Cmd) error { calls.Add(1); return nil }}
		err := g.clone(context.Background(), raw, "", gitNewDir(t))
		gitWantCode(t, err, "protocol_refused")
		if calls.Load() != 0 {
			t.Errorf("%q: ran %d commands, want 0", raw, calls.Load())
		}
	}
}

func TestClone_RefusesHeaderInjection(t *testing.T) {
	var calls atomic.Int32
	g := &gitCloner{git: os.Args[0], run: func(*exec.Cmd) error { calls.Add(1); return nil }}
	err := g.clone(context.Background(), "https://corp.test/acme/app.git", "Bearer x\r\nX-Evil: 1", gitNewDir(t))
	gitWantCode(t, err, "failed")
	if calls.Load() != 0 {
		t.Fatal("ran a command with a bad Authorization value")
	}
}

func TestClone_TokenOnlyInEnv(t *testing.T) {
	requireGit(t)
	h := newGitHost(t)
	h.addRepo("/acme/app.git", map[string]string{"README.md": "hello"})
	token := gitSecretToken()
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	auth := "Basic " + b64

	var args, env []string
	g := gitHTTPCloner()
	g.run = func(cmd *exec.Cmd) error {
		args = slices.Clone(cmd.Args)
		env = slices.Clone(cmd.Env)
		return cmd.Run()
	}
	d := gitNewDir(t)
	if err := g.clone(context.Background(), h.URL()+"/acme/app.git", auth, d); err != nil {
		t.Fatalf("clone: %v", err)
	}
	for _, a := range args {
		if strings.Contains(a, token) || strings.Contains(a, b64) {
			t.Errorf("an argument holds the credential: %q", a)
		}
	}
	var holders []string
	for _, e := range env {
		if strings.Contains(e, b64) || strings.Contains(e, token) {
			holders = append(holders, e)
		}
	}
	if len(holders) != 1 || !strings.HasPrefix(holders[0], "GIT_CONFIG_VALUE_0=") {
		t.Fatalf("env entries holding the credential = %d, want only GIT_CONFIG_VALUE_0", len(holders))
	}
	reqs := h.requests()
	if len(reqs) == 0 {
		t.Fatal("host saw no request")
	}
	for _, r := range reqs {
		if r.Authorization != auth {
			t.Errorf("request %s carried the wrong Authorization", r.Path)
		}
		if r.UserInfo {
			t.Errorf("request %s carried user information", r.Path)
		}
	}
}

func TestClone_IgnoresParentGitConfig(t *testing.T) {
	requireGit(t)
	h := newGitHost(t)
	h.addRepo("/acme/app.git", map[string]string{
		"a.txt":          "hello",
		".gitattributes": "*.txt filter=lfs\n",
	})
	other := newGitHost(t)
	hostileTarget := newGitHost(t)

	scratch := t.TempDir()
	markers := filepath.Join(scratch, "markers")
	if err := os.MkdirAll(markers, 0o755); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash
	script := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		body := "#!/bin/sh\necho ran > \"" + slash(filepath.Join(markers, name+"-"+filepath.Base(dir))) + "\"\n"
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return slash(p)
	}
	globalHooks := filepath.Join(scratch, "ghooks")
	script(globalHooks, "post-checkout")
	templateDir := filepath.Join(scratch, "tpl")
	script(filepath.Join(templateDir, "hooks"), "post-checkout")
	fsmon := script(filepath.Join(scratch, "bin"), "fsmonitor")
	smudge := script(filepath.Join(scratch, "bin"), "smudge")
	helper := script(filepath.Join(scratch, "bin"), "credential")

	globalCfg := filepath.Join(scratch, "gitconfig")
	cfg := fmt.Sprintf(`[core]
	hooksPath = %q
	fsmonitor = %q
[init]
	templateDir = %q
[filter "lfs"]
	smudge = %q
	required = true
[submodule]
	recurse = true
[credential]
	helper = %q
[http]
	followRedirects = true
[url %q]
	insteadOf = %s
`, slash(globalHooks), fsmon, slash(templateDir), smudge, "!"+helper, other.URL()+"/", h.URL()+"/")
	if err := os.WriteFile(globalCfg, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(scratch, "trace.log")
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath'='"+slash(globalHooks)+"'")
	t.Setenv("GIT_TRACE_CURL", trace)

	// A hostile repo sits in the work folder, above the clone folder.
	workDir := t.TempDir()
	testGit(t, workDir, "init", "-q")
	hostileHooks := filepath.Join(workDir, "hostile-hooks")
	script(hostileHooks, "post-checkout")
	hostileFS := script(filepath.Join(workDir, "hostile-bin"), "fsmonitor")
	f, err := os.OpenFile(filepath.Join(workDir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "[core]\n\tfsmonitor = %q\n\thooksPath = %q\n[url %q]\n\tinsteadOf = %s\n",
		hostileFS, slash(hostileHooks), hostileTarget.URL()+"/", h.URL()+"/")
	f.Close()

	d := gitNewDirIn(t, workDir)
	token := gitSecretToken()
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
	if err := gitHTTPCloner().clone(context.Background(), h.URL()+"/acme/app.git", auth, d); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if left, _ := os.ReadDir(markers); len(left) != 0 {
		t.Errorf("%d marker files written: a script from the parent config ran", len(left))
	}
	if _, err := os.Stat(trace); err == nil {
		t.Error("the trace file exists: GIT_TRACE_CURL was passed through")
	}
	if n := len(other.requests()); n != 0 {
		t.Errorf("the rewrite target saw %d requests: url.insteadOf applied", n)
	}
	if n := len(hostileTarget.requests()); n != 0 {
		t.Errorf("the hostile repo's rewrite target saw %d requests: git read a repo above the clone folder", n)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(d.repo, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(cfgBytes, []byte(token)) || bytes.Contains(cfgBytes, []byte("Authorization")) {
		t.Error("the clone's config holds the credential")
	}
}

func TestClone_PlantedContentHasNoEffect(t *testing.T) {
	requireGit(t)
	h := newGitHost(t)
	h.addRepo("/acme/sub.git", map[string]string{"secret.txt": "nope"})
	h.addRepo("/acme/app.git",
		map[string]string{
			"README.md":      "hello",
			".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		},
		withSymlink("link", "../../../outside/secret"),
		withSubmodule("sub", h.URL()+"/acme/sub.git"),
		withLFSPointer("model.bin"),
	)
	d := gitNewDir(t)
	if err := gitHTTPCloner().clone(context.Background(), h.URL()+"/acme/app.git", "", d); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if _, err := tidy(d.repo, 1<<20); err != nil {
		t.Fatalf("tidy: %v", err)
	}
	link := filepath.Join(d.repo, "link")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Errorf("link mode = %v, want a regular file", info.Mode())
	}
	if b, _ := os.ReadFile(link); string(b) != "../../../outside/secret" {
		t.Errorf("link content = %q, want the target text", b)
	}
	if entries, err := os.ReadDir(filepath.Join(d.repo, "sub")); err == nil && len(entries) != 0 {
		t.Errorf("submodule folder holds %d entries, want none", len(entries))
	}
	if b, _ := os.ReadFile(filepath.Join(d.repo, "model.bin")); string(b) != gitLFSPointer {
		t.Errorf("model.bin = %q, want the pointer text", b)
	}
	for _, r := range h.requests() {
		if strings.HasPrefix(r.Path, "/acme/sub.git") {
			t.Errorf("the host saw a request for the submodule repo: %s", r.Path)
		}
	}
}

func TestClone_RedirectRefused(t *testing.T) {
	requireGit(t)
	var second atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		second.Add(1)
		http.NotFound(w, r)
	}))
	defer target.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusMovedPermanently)
	}))
	defer first.Close()

	err := gitHTTPCloner().clone(context.Background(), first.URL+"/acme/app.git", "Bearer abc", gitNewDir(t))
	var ce *cloneError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a cloneError", err)
	}
	if n := second.Load(); n != 0 {
		t.Fatalf("the redirect target saw %d requests, want 0", n)
	}
}

func TestClone_ErrorHoldsNoSecret(t *testing.T) {
	token := gitSecretToken()
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	auth := "Basic " + b64
	rawURL := "https://corp.test/acme/app.git"

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	g := &gitCloner{git: os.Args[0], run: func(cmd *exec.Cmd) error {
		fmt.Fprintf(cmd.Stderr, "fatal: unable to access '%s': bad\nremote: %s\nAuthorization: %s\n", rawURL, token, auth)
		return errors.New("exit status 1")
	}}
	err := g.clone(context.Background(), rawURL, auth, gitNewDir(t))
	var ce *cloneError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a cloneError", err)
	}
	for _, text := range []string{err.Error(), logs.String()} {
		for _, secret := range []string{token, b64, rawURL, "corp.test", "Authorization"} {
			if strings.Contains(text, secret) {
				t.Errorf("%q leaks %q", text, secret)
			}
		}
	}
	if want := "git clone failed: " + ce.Code; err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestClone_CallerContextWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &gitCloner{git: os.Args[0], run: func(*exec.Cmd) error { cancel(); return errors.New("killed") }}
	err := g.clone(ctx, "https://corp.test/acme/app.git", "", gitNewDir(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestClone_OwnTimeoutIsTimeout(t *testing.T) {
	g := &gitCloner{git: os.Args[0], timeout: time.Millisecond, run: func(cmd *exec.Cmd) error {
		time.Sleep(50 * time.Millisecond)
		return errors.New("killed")
	}}
	err := g.clone(context.Background(), "https://corp.test/acme/app.git", "", gitNewDir(t))
	gitWantCode(t, err, "timeout")
}

func TestClone_NoGitIsAnError(t *testing.T) {
	g := &gitCloner{git: filepath.Join(t.TempDir(), "no-such-git")}
	if _, err := g.lookPath(); err == nil {
		t.Fatal("lookPath found a missing program")
	}
	err := g.clone(context.Background(), "https://corp.test/acme/app.git", "", gitNewDir(t))
	gitWantCode(t, err, "failed")
}

func TestTidy(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "hello")
	write("sub/b.txt", "world")
	write(".git/inner", "kept")

	wantRemoved := 0
	var planted []string
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err == nil {
		planted = append(planted, "link")
		wantRemoved++
		if err := os.Symlink("a.txt", filepath.Join(dir, ".git", "innerlink")); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Logf("symlinks unavailable here: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := exec.Command("mkfifo", filepath.Join(dir, "pipe")).Run(); err == nil {
			planted = append(planted, "pipe")
			wantRemoved++
		} else {
			t.Logf("mkfifo unavailable: %v", err)
		}
	}

	removed, err := tidy(dir, 1<<20)
	if err != nil {
		t.Fatalf("tidy: %v", err)
	}
	if removed != wantRemoved {
		t.Errorf("removed = %d, want %d", removed, wantRemoved)
	}
	for _, p := range planted {
		if _, err := os.Lstat(filepath.Join(dir, p)); err == nil {
			t.Errorf("%s was not removed", p)
		}
	}
	for _, p := range []string{"a.txt", "sub/b.txt", ".git/inner"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if len(planted) > 0 && slices.Contains(planted, "link") {
		if _, err := os.Lstat(filepath.Join(dir, ".git", "innerlink")); err != nil {
			t.Error(".git was walked: a link inside it was removed")
		}
	}

	_, err = tidy(dir, 3)
	gitWantCode(t, err, "too_large")
}

func TestNewCloneDir_Layout(t *testing.T) {
	work := t.TempDir()
	d, err := newCloneDir(work)
	if err != nil {
		t.Fatal(err)
	}
	defer d.remove()
	if !strings.HasPrefix(filepath.Base(d.root), clonePrefix) || filepath.Dir(d.root) != work {
		t.Errorf("root = %q", d.root)
	}
	for _, sub := range []string{"hooks", "template", "home"} {
		if info, err := os.Stat(filepath.Join(d.root, sub)); err != nil || !info.IsDir() {
			t.Errorf("%s: %v", sub, err)
		}
	}
	if d.repo != filepath.Join(d.root, "repo") {
		t.Errorf("repo = %q", d.repo)
	}
	if _, err := os.Stat(d.repo); err == nil {
		t.Error("repo folder exists before the clone")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(d.root); info.Mode().Perm() != 0o700 {
			t.Errorf("root mode = %v, want 0700", info.Mode().Perm())
		}
	}
}

func TestCloneDir_RemoveDeletesEverything(t *testing.T) {
	requireGit(t)
	h := newGitHost(t)
	h.addRepo("/acme/app.git", map[string]string{"README.md": "hello"})
	d, err := newCloneDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := gitHTTPCloner().clone(context.Background(), h.URL()+"/acme/app.git", "", d); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if err := d.remove(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Lstat(d.root); !os.IsNotExist(err) {
		t.Fatalf("root still there: %v", err)
	}
}

func TestSweep(t *testing.T) {
	work := t.TempDir()
	now := time.Now()
	old := now.Add(-7 * time.Hour)
	recent := now.Add(-2 * time.Hour)
	mk := func(name string, mtime time.Time) string {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Join(p, "inner"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldClone := mk(clonePrefix+"old", old)
	freshClone := mk(clonePrefix+"fresh", now)
	recentClone := mk(clonePrefix+"recent", recent)
	otherOld := mk("unrelated", old)

	sweep(work, now)

	if _, err := os.Stat(oldClone); !os.IsNotExist(err) {
		t.Error("the old clone folder was not removed")
	}
	if _, err := os.Stat(freshClone); err != nil {
		t.Error("the fresh clone folder was removed")
	}
	if _, err := os.Stat(recentClone); err != nil {
		t.Error("a two hour old clone folder was removed")
	}
	if _, err := os.Stat(otherOld); err != nil {
		t.Error("an unrelated folder was removed")
	}
}

// versionCloner is a cloner whose version check prints out, or fails with
// runErr.
func versionCloner(out string, runErr error, seen *[]*exec.Cmd) *gitCloner {
	return &gitCloner{git: os.Args[0], run: func(cmd *exec.Cmd) error {
		if seen != nil {
			*seen = append(*seen, cmd)
		}
		if runErr != nil {
			return runErr
		}
		_, _ = cmd.Stdout.Write([]byte(out))
		return nil
	}}
}

func TestCheckVersion(t *testing.T) {
	cases := []struct {
		name, out string
		runErr    error
		version   string
		wantErr   string
	}{
		{name: "old", out: "git version 2.25.1\n", version: "2.25.1", wantErr: "git 2.32 or later is needed, and this git is 2.25"},
		{name: "just below", out: "git version 2.31.8\n", version: "2.31.8", wantErr: "git 2.32 or later is needed, and this git is 2.31"},
		{name: "floor", out: "git version 2.32.0\n", version: "2.32.0"},
		{name: "windows", out: "git version 2.45.1.windows.1\n", version: "2.45.1"},
		{name: "apple", out: "git version 2.39.3 (Apple Git-145)\n", version: "2.39.3"},
		{name: "next major", out: "git version 3.0.0\n", version: "3.0.0"},
		{name: "a release candidate", out: "git version 2.52.rc1\n", version: "2.52"},
		{name: "empty", out: "", wantErr: "could not tell the git version"},
		{name: "garbage", out: "hello", wantErr: "could not tell the git version"},
		{name: "run error", runErr: errors.New("boom secret"), wantErr: "could not tell the git version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			version, err := versionCloner(tc.out, tc.runErr, nil).checkVersion(context.Background())
			if version != tc.version {
				t.Errorf("version %q, want %q", version, tc.version)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			pr := connector.ProblemOf(err)
			if pr == nil || pr.Code != connector.CodeProviderError || pr.Message != tc.wantErr {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "hello") {
				t.Fatalf("the error holds output: %v", err)
			}
		})
	}
}

func TestFindGit_NotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if g := FindGit(context.Background()); g != (Git{}) {
		t.Errorf("found %+v", g)
	}
}

func TestCheckVersion_CommandIsMinimal(t *testing.T) {
	var seen []*exec.Cmd
	if _, err := versionCloner("git version 2.45.0\n", nil, &seen).checkVersion(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("%d commands ran", len(seen))
	}
	cmd := seen[0]
	if !slices.Equal(cmd.Args[1:], []string{"--version"}) {
		t.Fatalf("args = %q", cmd.Args)
	}
	if cmd.Stderr != nil {
		t.Error("stderr is not dropped")
	}
	for _, kv := range cmd.Env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "PATH", "LANG", "LC_ALL", "GIT_CONFIG_NOSYSTEM":
		default:
			t.Errorf("unexpected variable %q", name)
		}
	}
}
