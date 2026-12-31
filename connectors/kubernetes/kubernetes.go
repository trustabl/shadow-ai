// Package kubernetes is the connector for a Kubernetes cluster: it lists the
// cluster's pods through its API, with an account that may list pods and jobs
// and nothing else, and reports each agent among them by its image's digest.
//
// A container is an agent by the signs package workloads names: its pod's
// trustabl.ai/agent annotation, an image built from a repo the run found agents
// in (read from the image's labels, in a registry the settings name), or a model
// provider's key handed to it by name. Replicas of one workload are one
// sighting, and one image in many clusters is one agent with a sighting in each.
//
// The cluster is named in one of two ways: explicitly (api_url and token_file,
// with ca_file when the cluster's authority is not a system one), or by a
// kubeconfig file and a context in it. The token, key and certificate stay in
// the user's files and are read into memory each pass. A kubeconfig login that
// runs a command (exec, auth-provider) is never run: the pass is refused.
package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/ociimage"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
)

// ID names this connector.
const ID = "cluster-kubernetes"

// The gaps this connector names, when a pass meets them.
const (
	// GapCronJobsUnnamed: the account may not list jobs, so a cron job's pods
	// are named by their job, which changes on every run.
	GapCronJobsUnnamed = "cron-jobs-unnamed"
	// GapPods: the pod listing stopped before its end.
	GapPods = "pods"
)

// labelBudget bounds the time one pass spends reading image labels: past it, the
// rest of the pass's images go unlinked, and the gap says so.
const labelBudget = 2 * time.Minute

const (
	pageSize = 500
	maxPages = 2000
	api      = "kubernetes"
)

// Connector is the Kubernetes connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Kubernetes",
		Roles:    []connector.Role{connector.RoleFound},
		Category: connector.CategoryCloud,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings: []connector.Field{
				{Name: "name", Check: checkName},
				{Name: "api_url", Check: platform.CheckURL},
				{Name: "ca_file"},
				{Name: "token_file"},
				{Name: "kubeconfig"},
				{Name: "context"},
				{Name: "registries", List: true, Check: ociimage.CheckRegistry},
			},
			Ways: []connector.Way{
				{Needs: []string{"api_url", "token_file"}, Takes: []string{"ca_file"}},
				{Needs: []string{"kubeconfig"}, Takes: []string{"context"}},
			},
			AddressSettings: []string{"api_url", "token_file", "kubeconfig", "context"},
			Requirements: []string{
				"A cluster's API server this machine can reach",
				"Either api_url with token_file (and ca_file for a private authority), or kubeconfig with an optional context",
				"Image labels are read only from the registries named in the registries setting; with none named, none are read",
			},
			Permissions: []string{
				"An account that may list pods in every namespace, and jobs if cron jobs should be named, and nothing else",
				"A kubeconfig login by token, token file or client certificate: a login that runs a command is refused",
			},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeEnv, Name: "KUBECONFIG"},
			{Kind: connector.ProbeEnv, Name: "KUBERNETES_SERVICE_HOST"},
			{Kind: connector.ProbeFile, Name: "~/.kube/config"},
			{Kind: connector.ProbeCommand, Name: "kubectl"},
		},
		Gaps:  []string{workloads.GapUnsignedAgents},
		Needs: []string{connector.NeedRepos},
	}
}

func checkName(v string) string {
	if !clusterName.MatchString(v) {
		return "must be lowercase letters, digits, dots and dashes"
	}
	return ""
}

type ownerRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type pod struct {
	Metadata struct {
		Name            string            `json:"name"`
		Namespace       string            `json:"namespace"`
		Labels          map[string]string `json:"labels"`
		Annotations     map[string]string `json:"annotations"`
		OwnerReferences []ownerRef        `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		Containers []struct {
			Name  string `json:"name"`
			Image string `json:"image"`
			Env   []struct {
				Name string `json:"name"`
			} `json:"env"`
		} `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase             string `json:"phase"`
		ContainerStatuses []struct {
			Name    string `json:"name"`
			Image   string `json:"image"`
			ImageID string `json:"imageID"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

type job struct {
	Metadata struct {
		Name            string     `json:"name"`
		Namespace       string     `json:"namespace"`
		OwnerReferences []ownerRef `json:"ownerReferences"`
	} `json:"metadata"`
}

// pass is what one pass goes by, read and checked before it asks the cluster
// anything.
type pass struct {
	name   string
	client *connector.Client
	base   *url.URL
	bearer string
	images *ociimage.Reader
}

// begin reads the settings and the files they name, or says why they cannot be used.
func begin(in connector.Input) (pass, error) {
	t, err := resolve(in.Settings)
	if err != nil {
		return pass{}, err
	}
	// One call carries both the authority and the client certificate: each
	// WithTLS replaces the transport.
	p := pass{client: in.Client.WithTLS(t.roots, t.certs), bearer: t.bearer}
	if p.base, err = p.client.BaseURL(t.server); err != nil {
		return pass{}, refuse("the cluster's API address is not usable: %v", err)
	}
	p.name = strings.TrimSpace(in.Settings["name"])
	if p.name == "" {
		p.name = t.name
	}
	if p.name == "" {
		return pass{}, refuse("no name could be made from the cluster: set TRUSTABL_CLUSTER_KUBERNETES_NAME")
	}
	if checkName(p.name) != "" {
		return pass{}, refuse("the name setting must be lowercase letters, digits, dots and dashes")
	}
	if p.images, err = ociimage.NewReader(in.Client, in.List("registries")); err != nil {
		return pass{}, refuse("the registries setting names a registry that cannot be read")
	}
	return p, nil
}

// Check says why a pass would be refused before it asks the cluster anything.
func (*Connector) Check(in connector.Input) error {
	_, err := begin(in)
	return err
}

// Sync reads the cluster once.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	t, err := begin(in)
	if err != nil {
		return nil, err
	}
	name, client, base, images := t.name, t.client, t.base, t.images
	labels := len(in.List("registries")) > 0
	repos := map[string]bool{}
	if in.Run != nil {
		for _, r := range in.Run.ReposWithAgents() {
			repos[r] = true
		}
	}

	out := &connector.Output{ClusterRead: name}
	cronOf := map[string]string{} // namespace/job to its cron job
	complete, err := list(ctx, client, base, t.bearer, "/apis/batch/v1/jobs", func(raw json.RawMessage) error {
		var j job
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
		out.Read++
		for _, o := range j.Metadata.OwnerReferences {
			if o.Kind == "CronJob" {
				cronOf[j.Metadata.Namespace+"/"+j.Metadata.Name] = o.Name
			}
		}
		return nil
	})
	switch {
	case err != nil:
		// A cron job's name only reads better than its job's: the pods still count.
		out.AddGap(GapCronJobsUnnamed, platform.GapReason(err))
		cronOf = map[string]string{}
	case !complete:
		out.AddGap(GapCronJobsUnnamed, connector.CodeLimitReached)
	default:
		out.Read++
	}

	var pods []pod
	podsRead := 0
	complete, err = list(ctx, client, base, t.bearer, "/api/v1/pods", func(raw json.RawMessage) error {
		var p pod
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		out.Read++
		podsRead++
		// A pod that failed or finished runs nothing.
		if p.Status.Phase != "Running" && p.Status.Phase != "Pending" {
			return nil
		}
		// Keep what is read and nothing else: a cluster holds many pods.
		p.Metadata.Labels = map[string]string{"pod-template-hash": p.Metadata.Labels["pod-template-hash"]}
		p.Metadata.Annotations = map[string]string{
			workloads.AgentMark:     p.Metadata.Annotations[workloads.AgentMark],
			workloads.AgentTypeMark: p.Metadata.Annotations[workloads.AgentTypeMark],
		}
		pods = append(pods, p)
		return nil
	})
	switch {
	case err != nil && podsRead == 0:
		return nil, err
	case err != nil:
		out.AddGap(GapPods, platform.GapReason(err))
	case !complete:
		out.AddGap(GapPods, connector.CodeLimitReached)
	default:
		out.Read++
	}

	seen := map[string]bool{}
	labelsUntil := time.Now().Add(labelBudget)
	leftOut := 0
	var sightings []workloads.Sighting
	for _, p := range pods {
		workload := workloadOf(p, cronOf)
		if len(p.Status.ContainerStatuses) == 0 {
			// A pod that has not started, such as one not yet scheduled, has no
			// image id to name an agent by. One that shows a sign of an agent
			// is a gap, not dropped unseen.
			for _, ct := range p.Spec.Containers {
				if agent, _ := signsOf(p, ct.Name).Agent(); agent {
					out.AddGap(workloads.GapImagesWithoutDigest, connector.CodeNotVisible)
					break
				}
			}
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			ref, ok := ociimage.ParseRef(cs.ImageID)
			if !ok {
				// An image loaded onto the node rather than pulled has a bare
				// digest for its id: the runtime's name for the image, else
				// the pod's, names it.
				ref, ok = ociimage.LocalRef(cs.ImageID, cs.Image, specImage(p, cs.Name))
			}
			if !ok {
				out.AddGap(workloads.GapImagesWithoutDigest, connector.CodeNotVisible)
				continue
			}
			key := p.Metadata.Namespace + "/" + workload + "/" + ref.Digest
			if seen[key] {
				continue // another replica
			}
			signs := signsOf(p, cs.Name)
			// Labels are read only from the registries the setting names: with
			// none named, nothing is read and nothing is unread. The gap is for
			// an image outside the named registries, or a read that failed.
			source := ""
			switch {
			case !labels:
			case !images.Allowed(ref):
				out.AddGap(workloads.GapImageLabelsUnread, connector.CodeNotVisible)
			case !time.Now().Before(labelsUntil):
				out.AddGap(workloads.GapImageLabelsUnread, connector.CodeLimitReached)
			default:
				// A registry that cannot be read leaves this image unlinked, not
				// the pass failed: the labels are a link, not the inventory.
				if s, err := images.SourceRepo(ctx, ref); err == nil {
					source = s
				} else {
					out.AddGap(workloads.GapImageLabelsUnread, platform.GapReason(err))
				}
			}
			signs.RepoWithAgents = source != "" && repos[source]
			agent, confidence := signs.Agent()
			if !agent {
				continue
			}
			seen[key] = true
			sightings = append(sightings, workloads.Sighting{
				Source:  "cluster:" + name,
				Cluster: name, Namespace: p.Metadata.Namespace, Workload: workload, Name: nameOf(workload),
				Resource: workloads.Resource("kubernetes", name, p.Metadata.Namespace, workload, cs.Name),
				Image:    ref, SourceRepo: source,
				AgentType:  workloads.AgentType(p.Metadata.Annotations[workloads.AgentTypeMark]),
				Confidence: confidence,
			})
		}
	}
	sort.Slice(sightings, func(i, j int) bool {
		a, b := sightings[i], sightings[j]
		return a.Namespace+"/"+a.Workload+"/"+a.Image.Digest < b.Namespace+"/"+b.Workload+"/"+b.Image.Digest
	})
	for _, s := range sightings {
		out.Observations = append(out.Observations, s.Observation(in.Now))
		_, dropped := s.Keys()
		leftOut += dropped
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	return out, nil
}

// workloadOf names what runs a pod: a deployment through its replica set, a cron job
// through its job, a stateful set, a daemon set, or the pod alone.
func workloadOf(p pod, cronOf map[string]string) string {
	for _, o := range p.Metadata.OwnerReferences {
		switch o.Kind {
		case "ReplicaSet":
			if hash := p.Metadata.Labels["pod-template-hash"]; hash != "" && strings.HasSuffix(o.Name, "-"+hash) {
				return "deployment/" + strings.TrimSuffix(o.Name, "-"+hash)
			}
			return "replicaset/" + o.Name
		case "Job":
			if cron := cronOf[p.Metadata.Namespace+"/"+o.Name]; cron != "" {
				return "cronjob/" + cron
			}
			return "job/" + o.Name
		case "StatefulSet", "DaemonSet":
			return strings.ToLower(o.Kind) + "/" + o.Name
		}
	}
	return "pod/" + p.Metadata.Name
}

func nameOf(workload string) string {
	_, name, _ := strings.Cut(workload, "/")
	return name
}

// list reads every page of a collection, handing each item to each. It reports
// whether the listing was read to its end. An item that is not the JSON
// expected stops the listing.
func list(ctx context.Context, client *connector.Client, base *url.URL, bearer, path string, each func(json.RawMessage) error) (bool, error) {
	next := ""
	tokens := map[string]bool{}
	for range maxPages {
		u := *base
		u.Path = base.Path + path
		q := url.Values{"limit": {strconv.Itoa(pageSize)}}
		if next != "" {
			q.Set("continue", next)
		}
		u.RawQuery = q.Encode()
		header := http.Header{}
		if bearer != "" {
			header.Set("Authorization", "Bearer "+bearer)
		}
		var page struct {
			Items    []json.RawMessage `json:"items"`
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
		}
		if _, err := client.GetJSON(ctx, connector.Request{URL: u.String(), Template: path, API: api, Header: header}, &page); err != nil {
			return false, err
		}
		for _, item := range page.Items {
			if err := each(item); err != nil {
				return false, connector.Problemf(connector.CodeProviderError, "an item is not the JSON expected")
			}
		}
		if page.Metadata.Continue == "" {
			return true, nil
		}
		if tokens[page.Metadata.Continue] {
			return false, nil // a token seen before: the listing would never end
		}
		tokens[page.Metadata.Continue] = true
		next = page.Metadata.Continue
	}
	return false, nil
}

// signsOf is what the pod says of one of its containers: declared an agent by
// the annotation, or given a model provider's key by an environment variable's
// name.
func signsOf(p pod, container string) workloads.Signs {
	signs := workloads.Signs{Declared: workloads.Declared(p.Metadata.Annotations[workloads.AgentMark], container)}
	for _, ct := range p.Spec.Containers {
		if ct.Name != container {
			continue
		}
		for _, e := range ct.Env {
			signs.ProviderKey = signs.ProviderKey || workloads.ProviderKey(e.Name)
		}
	}
	return signs
}

// specImage is the image the pod's spec gives a container, or "".
func specImage(p pod, container string) string {
	for _, ct := range p.Spec.Containers {
		if ct.Name == container {
			return ct.Image
		}
	}
	return ""
}
