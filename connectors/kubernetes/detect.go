package kubernetes

import (
	"context"
	"net"
	"path/filepath"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

// The in-cluster service account's files.
const (
	inClusterDir   = "/var/run/secrets/kubernetes.io/serviceaccount/"
	inClusterToken = inClusterDir + "token"
	inClusterCA    = inClusterDir + "ca.crt"
)

// Detect finds where a cluster is named on this machine: the first file of
// KUBECONFIG, else ~/.kube/config (each by its current context), else the
// service account of a pod it runs in, else the first of those files that has
// contexts and picks none: Check then says what to set. It reads those files and
// nothing else: no command runs, no cluster is called, and the
// TRUSTABL_CLUSTER_KUBERNETES_* variables and the keychain are the detect
// package's. A cluster has no credential form, so it returns settings only.
func (*Connector) Detect(_ context.Context, env connector.Env) (connector.Availability, error) {
	const inHome = "~/.kube/config"
	var open connector.Availability
	if v, ok := env.Getenv("KUBECONFIG"); ok {
		if first := firstPath(v, env.GOOS); first != "" {
			a, current := fromFile(env, first, connector.Probe{Kind: connector.ProbeEnv, Name: "KUBECONFIG"}, "KUBECONFIG")
			if current {
				return a, nil
			}
			open = a
		}
	}
	if env.Home != "" {
		a, current := fromFile(env, filepath.Join(env.Home, ".kube", "config"), connector.Probe{Kind: connector.ProbeFile, Name: inHome}, inHome)
		if current {
			return a, nil
		}
		if !open.Detected {
			open = a
		}
	}
	if a := inCluster(env); a.Detected {
		return a, nil
	}
	return open, nil
}

// firstPath is the first file of a KUBECONFIG list.
func firstPath(v, goos string) string {
	sep := string(filepath.ListSeparator)
	switch goos {
	case "windows":
		sep = ";"
	case "":
	default:
		sep = ":"
	}
	first, _, _ := strings.Cut(v, sep)
	return strings.TrimSpace(first)
}

// fromFile reads a kubeconfig that has contexts. current is true when its current
// context leads to a cluster, whose name is then in the settings.
func fromFile(env connector.Env, path string, signal connector.Probe, from string) (a connector.Availability, current bool) {
	data, err := env.ReadFile(path)
	if err != nil || len(data) > maxFile {
		return connector.Availability{}, false
	}
	root, err := parseKubeconfig(data)
	if err != nil {
		return connector.Availability{}, false
	}
	if contexts, _ := root["contexts"].([]any); len(contexts) == 0 {
		return connector.Availability{}, false
	}
	settings := map[string]string{"kubeconfig": path}
	kc, err := pick(root, "")
	if name := sanitizeName(kc.clusterName); name != "" {
		settings["name"] = name
	}
	return connector.Availability{
		Detected: true,
		Signals:  []connector.Probe{signal},
		From:     from,
		Settings: settings,
	}, err == nil
}

// inCluster reads the signs of a pod: the service's address in the
// environment, and the account's token and certificate authority files.
func inCluster(env connector.Env) connector.Availability {
	host, _ := env.Getenv("KUBERNETES_SERVICE_HOST")
	port, _ := env.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return connector.Availability{}
	}
	if !mounted(env, inClusterToken) || !mounted(env, inClusterCA) {
		return connector.Availability{}
	}
	return connector.Availability{
		Detected: true,
		Signals:  []connector.Probe{{Kind: connector.ProbeEnv, Name: "KUBERNETES_SERVICE_HOST"}},
		From:     "the in-cluster service account",
		Settings: map[string]string{
			"name":       "in-cluster",
			"api_url":    "https://" + net.JoinHostPort(host, port),
			"token_file": inClusterToken,
			"ca_file":    inClusterCA,
		},
	}
}

// mounted is true when a pod holds this file of its service account. Env offers
// no stat, only a read, so the file is read and the content dropped at once (not
// held, not logged). Env reads no link either, and in a pod the name is one: the
// file is in the folder ..data beside it, so that a new token can replace the old
// one at once.
func mounted(env connector.Env, file string) bool {
	for _, path := range []string{file, inClusterDir + "..data/" + strings.TrimPrefix(file, inClusterDir)} {
		if _, err := env.ReadFile(path); err == nil {
			return true
		}
	}
	return false
}
