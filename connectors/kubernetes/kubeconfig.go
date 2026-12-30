package kubernetes

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/internal/yamlite"
)

// maxFile is the most a settings file may hold: a kubeconfig, a token, a
// certificate or a key is far smaller.
const maxFile = 1 << 20

// hint is what a refusal of a kubeconfig's login method tells the user to do.
const hint = "set TRUSTABL_CLUSTER_KUBERNETES_API_URL and TRUSTABL_CLUSTER_KUBERNETES_TOKEN_FILE, " +
	"or use a context with a token or a client certificate"

// pickOne is what to do about a kubeconfig that picks none of its contexts.
const pickOne = "set TRUSTABL_CLUSTER_KUBERNETES_CONTEXT to one of its contexts"

var clusterName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?$`)

// refuse is the connector's own refusal of its settings. The message names a
// setting or a kubeconfig field, never a value.
func refuse(format string, args ...any) error {
	return connector.Problemf(connector.CodeNotConnected, format, args...)
}

// readCapped reads a regular file of at most maxFile bytes.
//
// The path is checked before it is opened (a link is followed): opening a FIFO
// blocks until something writes to it, so a pass could hang.
func readCapped(path string) ([]byte, error) {
	pre, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !pre.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, errors.New("file too large")
	}
	return data, nil
}

// target is where a pass goes and how it proves itself.
type target struct {
	server string
	roots  *x509.CertPool
	certs  []tls.Certificate
	bearer string
	// name is the cluster's name when the settings give none.
	name string
}

// resolve turns the settings into a target: explicit (api_url and token_file)
// or a kubeconfig, never both. Files are read now, so a replaced token is the
// pass's own.
func resolve(settings map[string]string) (target, error) {
	get := func(k string) string { return strings.TrimSpace(settings[k]) }
	kubeconfig, ctxName := get("kubeconfig"), get("context")
	apiURL, tokenFile, caFile := get("api_url"), get("token_file"), get("ca_file")
	switch {
	case kubeconfig != "" && (apiURL != "" || tokenFile != "" || caFile != ""):
		return target{}, refuse("the kubeconfig setting cannot be combined with api_url, token_file or ca_file: use one mode")
	case kubeconfig != "":
		return fromKubeconfig(kubeconfig, ctxName)
	case ctxName != "":
		return target{}, refuse("the context setting needs the kubeconfig setting")
	case apiURL == "":
		return target{}, refuse("set api_url with token_file, or set kubeconfig")
	case tokenFile == "":
		return target{}, refuse("the token_file setting is not set")
	}
	t := target{server: apiURL}
	raw, err := readCapped(tokenFile)
	if err != nil {
		return target{}, refuse("the token_file setting names a file that cannot be read")
	}
	if t.bearer, err = bearerOf(string(raw)); err != nil {
		return target{}, refuse("the token_file holds no bearer token")
	}
	if caFile != "" {
		pem, err := readCapped(caFile)
		if err != nil {
			return target{}, refuse("the ca_file setting names a file that cannot be read")
		}
		if t.roots, err = poolOf(pem); err != nil {
			return target{}, refuse("the ca_file holds no certificate")
		}
	}
	if u, err := url.Parse(apiURL); err == nil {
		t.name = sanitizeName(u.Hostname())
	}
	return t, nil
}

// bearerOf trims a token and checks it is one header value of visible
// characters.
func bearerOf(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] > 0x7e {
			return "", errors.New("not a token")
		}
	}
	return s, nil
}

func poolOf(pem []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("no certificate")
	}
	return pool, nil
}

// sanitizeName makes s fit the cluster name pattern, or returns "".
func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), ".-")
	if len(name) > 63 {
		name = strings.Trim(name[:63], ".-")
	}
	if !clusterName.MatchString(name) {
		return ""
	}
	return name
}

// The kubeconfig, as yamlite reads it: maps, lists and strings.

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// entry finds the item of a named list (clusters, users, contexts) and
// returns the map under key.
func entry(root map[string]any, list, name, key string) (map[string]any, bool) {
	items, _ := root[list].([]any)
	for _, it := range items {
		m := asMap(it)
		if m != nil && asString(m["name"]) == name {
			return asMap(m[key]), true
		}
	}
	return nil, false
}

// kubeContext is the context a kubeconfig names, with the cluster and user it
// points to. user is nil when the context names none the file holds.
type kubeContext struct {
	cluster, user         map[string]any
	clusterName, userName string
}

// pick finds a context: ctxName, or the kubeconfig's current-context.
func pick(root map[string]any, ctxName string) (kubeContext, error) {
	given := ctxName != ""
	if !given {
		ctxName = asString(root["current-context"])
	}
	if ctxName == "" {
		return kubeContext{}, refuse("the kubeconfig names no current-context: %s", pickOne)
	}
	c, ok := entry(root, "contexts", ctxName, "context")
	if !ok {
		if given {
			return kubeContext{}, refuse("the context setting names no context the kubeconfig holds")
		}
		return kubeContext{}, refuse("the kubeconfig's current-context names no context it holds: %s", pickOne)
	}
	out := kubeContext{clusterName: asString(c["cluster"]), userName: asString(c["user"])}
	cluster, ok := entry(root, "clusters", out.clusterName, "cluster")
	if !ok {
		return kubeContext{}, refuse("the kubeconfig's context names no cluster it holds")
	}
	out.cluster = cluster
	out.user, _ = entry(root, "users", out.userName, "user")
	return out, nil
}

func parseKubeconfig(data []byte) (map[string]any, error) {
	v, err := yamlite.Parse(data)
	if err != nil {
		return nil, err
	}
	root := asMap(v)
	if root == nil {
		return nil, errors.New("the kubeconfig is not a map")
	}
	return root, nil
}

func fromKubeconfig(path, ctxName string) (target, error) {
	data, err := readCapped(path)
	if err != nil {
		return target{}, refuse("the kubeconfig setting names a file that cannot be read")
	}
	root, err := parseKubeconfig(data)
	if err != nil {
		// yamlite's error names a line and nothing from the file.
		return target{}, refuse("the kubeconfig could not be read: %v", err)
	}
	kc, err := pick(root, ctxName)
	if err != nil {
		return target{}, err
	}
	dir := filepath.Dir(path)

	if v := strings.ToLower(asString(kc.cluster["insecure-skip-tls-verify"])); v != "" && v != "false" {
		return target{}, refuse("the kubeconfig's cluster skips TLS verification, which Discover never does: %s", hint)
	}
	t := target{server: asString(kc.cluster["server"]), name: sanitizeName(kc.clusterName)}
	if t.server == "" {
		return target{}, refuse("the kubeconfig's cluster names no server")
	}

	user := kc.user
	if user == nil {
		return target{}, refuse("the kubeconfig's context names no user it holds: %s", hint)
	}
	for _, field := range []string{"exec", "auth-provider"} {
		if v, ok := user[field]; ok && v != nil {
			return target{}, refuse("the kubeconfig's user logs in through %s, which Discover never runs: %s", field, hint)
		}
	}
	if asString(user["username"]) != "" || asString(user["password"]) != "" {
		return target{}, refuse("the kubeconfig's user logs in with a password, which Discover does not use: %s", hint)
	}

	pem, err := dataOrFile(kc.cluster, "certificate-authority", dir)
	if err != nil {
		return target{}, refuse("the kubeconfig's certificate-authority cannot be read")
	}
	if pem != nil {
		if t.roots, err = poolOf(pem); err != nil {
			return target{}, refuse("the kubeconfig's certificate-authority holds no certificate")
		}
	}

	token := asString(user["token"])
	if token == "" {
		if f := asString(user["tokenFile"]); f != "" {
			raw, err := readCapped(resolvePath(dir, f))
			if err != nil {
				return target{}, refuse("the kubeconfig's tokenFile cannot be read")
			}
			token = string(raw)
		}
	}
	if token != "" {
		if t.bearer, err = bearerOf(token); err != nil {
			return target{}, refuse("the kubeconfig's token is not a bearer token")
		}
	}

	certPEM, err := dataOrFile(user, "client-certificate", dir)
	if err != nil {
		return target{}, refuse("the kubeconfig's client-certificate cannot be read")
	}
	keyPEM, err := dataOrFile(user, "client-key", dir)
	if err != nil {
		return target{}, refuse("the kubeconfig's client-key cannot be read")
	}
	if certPEM != nil || keyPEM != nil {
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return target{}, refuse("the kubeconfig's client-certificate and client-key are not a certificate with its key")
		}
		t.certs = []tls.Certificate{pair}
	}
	if t.bearer == "" && t.certs == nil {
		return target{}, refuse("the kubeconfig's user holds no token or client certificate: %s", hint)
	}
	return t, nil
}

func resolvePath(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// dataOrFile reads a kubeconfig value given as base64 in <key>-data or as the
// path <key>. It returns nil, nil when the kubeconfig gives neither.
func dataOrFile(m map[string]any, key, dir string) ([]byte, error) {
	if d := asString(m[key+"-data"]); d != "" {
		d = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, d)
		out, err := base64.StdEncoding.DecodeString(d)
		if err != nil {
			return nil, errors.New("not base64")
		}
		return out, nil
	}
	if p := asString(m[key]); p != "" {
		return readCapped(resolvePath(dir, p))
	}
	return nil, nil
}
