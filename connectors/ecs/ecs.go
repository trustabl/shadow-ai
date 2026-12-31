// Package ecs is the connector for Amazon ECS: it reads the running tasks of
// every cluster in the regions named, and reports each agent among their
// containers by its image's digest, with the signs the workloads package
// names: a trustabl.ai/agent label on the container's definition, an image
// built from a repo the run found agents in, or a model provider's key handed
// to it by name (an environment variable or a secret in its definition, or a
// variable its task was started with, never a value).
package ecs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/internal/ociimage"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/connectors/internal/workloads"
)

// ID names this connector.
const ID = "cloud-ecs"

// SettingRegistries lists the registries whose images' labels may be read. An
// image's labels are read only from a registry named here: with none named, no
// label is read and no gap is raised for it. ECR asks for AWS credentials of
// its own, which this does not use.
const SettingRegistries = "registries"

// The gaps this connector names, besides the workloads package's.
const (
	// GapRegions: a region's clusters could not be listed.
	GapRegions = "regions"
	// GapClusters: a cluster's tasks, or a task definition, could not be read.
	GapClusters = "clusters"
	// GapUnrecognisedResources: a cluster ARN is not one of the shape this
	// reads, so the cluster was left out.
	GapUnrecognisedResources = "unrecognised-resources"
)

const (
	target   = "AmazonEC2ContainerServiceV20141113."
	api      = "ecs"
	pageSize = 100
	maxPages = 1000
	// labelsWithin bounds the time spent reading image labels in one pass.
	labelsWithin = 2 * time.Minute
)

var (
	regionShape  = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]{1,2}$`)
	clusterARN   = regexp.MustCompile(`^arn:aws[a-z-]*:ecs:([a-z0-9-]+):([0-9]{12}):cluster/([A-Za-z0-9_-]{1,255})$`)
	workloadName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$`)
)

// Connector is the ECS connector.
type Connector struct {
	// rolesOnly reads AWS with an IAM role only (awsread.RolesOnly).
	rolesOnly bool
}

// New returns the connector.
func New() *Connector { return &Connector{} }

// NewRolesOnly returns the connector as the Docker image has it: it reads with
// the IAM role of its task, pod or instance, and takes no key and no profile.
func NewRolesOnly() *Connector { return &Connector{rolesOnly: true} }

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	info := connector.Info{
		ID:       ID,
		Name:     "Amazon ECS",
		Roles:    []connector.Role{connector.RoleFound},
		Category: connector.CategoryCloud,
		Mode:     connector.ModeSnapshot,
		Spec: connector.Spec{
			Settings:    append(awsread.Settings(), connector.Field{Name: SettingRegistries, List: true, Check: ociimage.CheckRegistry}),
			Credentials: awsread.CredentialForms(),
			Ambient:     awsread.Ambient,
			Requirements: []string{
				"An AWS account with ECS clusters, and an identity there that may read them",
				"Image labels are read only from the registries named in the registries setting; with none named, none are read",
			},
			Permissions: []string{
				"ecs:ListClusters, ecs:ListTasks, ecs:DescribeTasks and ecs:DescribeTaskDefinition",
			},
		},
		Probes: awsread.Probes(),
		Gaps:   []string{workloads.GapUnsignedAgents},
		Needs:  []string{connector.NeedRepos},
	}
	if c.rolesOnly {
		return awsread.RolesOnly(info)
	}
	return info
}

// Detect reads local AWS signals only.
func (c *Connector) Detect(_ context.Context, env connector.Env) (connector.Availability, error) {
	if c.rolesOnly {
		return awsread.DetectRole(env), nil
	}
	return awsread.Detect(env), nil
}

type task struct {
	Group             string `json:"group"`
	TaskDefinitionARN string `json:"taskDefinitionArn"`
	Containers        []struct {
		Name        string `json:"name"`
		Image       string `json:"image"`
		ImageDigest string `json:"imageDigest"`
	} `json:"containers"`
	// Overrides is what the task was given when it started, on top of its
	// definition.
	Overrides struct {
		ContainerOverrides []containerOverride `json:"containerOverrides"`
	} `json:"overrides"`
}

// containerOverride holds an override's names and nothing else: its environment
// is read for its names, and its values are never decoded.
type containerOverride struct {
	Name        string `json:"name"`
	Environment []struct {
		Name string `json:"name"`
	} `json:"environment"`
}

// containerDefinition holds a definition's names and nothing else: its
// environment and secrets are read for their names, and their values are never
// decoded.
type containerDefinition struct {
	Name        string `json:"name"`
	Environment []struct {
		Name string `json:"name"`
	} `json:"environment"`
	Secrets []struct {
		Name string `json:"name"`
	} `json:"secrets"`
	DockerLabels map[string]string `json:"dockerLabels"`
}

// call sends one ECS operation.
func call(ctx context.Context, c *awsread.Client, op string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	h := http.Header{}
	h.Set("Content-Type", "application/x-amz-json-1.1")
	h.Set("X-Amz-Target", target+op)
	return c.Do(ctx, http.MethodPost, "/", "/ECS."+op, nil, body, h, out)
}

// pass is the state of one Sync.
type pass struct {
	in     connector.Input
	out    *connector.Output
	repos  map[string]bool
	images *ociimage.Reader
	seen   map[string]bool
	gaps   map[string]bool
	// sightings are the agents found.
	sightings   []workloads.Sighting
	labelsUntil time.Time
	// spent is set when the request budget ran out: nothing more is read.
	spent bool
	// labels is set when the registries setting names a registry: image labels
	// are read from those only.
	labels bool
}

// Sync reads every region once. It fails only when nothing could be read: a
// region or cluster that fails is a gap and the pass goes on.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	authFrom := awsread.AuthFrom
	if c.rolesOnly {
		authFrom = awsread.RoleAuthFrom
	}
	auth, err := authFrom(in)
	if err != nil {
		return nil, err
	}
	var regions []string
	seen := map[string]bool{}
	for _, r := range in.List(awsread.SettingRegions) {
		if !regionShape.MatchString(r) {
			return nil, connector.Problemf(connector.CodeNotConnected, "the %s setting holds an entry that is not an AWS region", awsread.SettingRegions)
		}
		if !seen[r] {
			seen[r] = true
			regions = append(regions, r)
		}
	}
	images, err := ociimage.NewReader(in.Client, in.List(SettingRegistries))
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the %s setting names an entry that is not a registry this client may read", SettingRegistries)
	}
	creds, err := awsread.Credentials(ctx, auth)
	if err != nil {
		return nil, err
	}

	p := &pass{in: in, out: &connector.Output{}, repos: map[string]bool{}, images: images,
		seen: map[string]bool{}, gaps: map[string]bool{}, labels: len(in.List(SettingRegistries)) > 0, labelsUntil: time.Now().Add(labelsWithin)}
	if in.Run != nil {
		for _, r := range in.Run.ReposWithAgents() {
			p.repos[r] = true
		}
	}
	var firstErr error
	failed := 0
	for _, region := range regions {
		endpoint := in.Endpoint("ecs", "")
		if endpoint == "" {
			endpoint = "https://ecs." + region + ".amazonaws.com"
			if strings.HasPrefix(region, "cn-") {
				endpoint += ".cn"
			}
		}
		base, err := in.Client.BaseURL(endpoint)
		if err != nil {
			return nil, connector.Problemf(connector.CodeNotConnected, "the ECS endpoint is not one this client may read")
		}
		r := &awsread.Client{HTTP: in.Client, Creds: creds, Service: "ecs", Region: region, API: api, Base: base}
		if err := p.region(ctx, r); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failed++
			if firstErr == nil {
				firstErr = err
			}
			p.out.AddGap(GapRegions, platform.GapReason(err))
		}
		if p.spent {
			break
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if p.out.Read == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, connector.Problemf(connector.CodeProviderError, "nothing could be read from ECS")
	}

	sort.Slice(p.sightings, func(i, j int) bool {
		a, b := p.sightings[i], p.sightings[j]
		return a.Source+a.Cluster+"/"+a.Workload+"/"+a.Image.Digest < b.Source+b.Cluster+"/"+b.Workload+"/"+b.Image.Digest
	})
	leftOut := 0
	for _, s := range p.sightings {
		_, dropped := s.Keys()
		leftOut += dropped
		p.out.Observations = append(p.out.Observations, s.Observation(in.Now))
	}
	for _, g := range []string{workloads.GapImageLabelsUnread, workloads.GapImagesWithoutDigest} {
		if p.gaps[g] {
			p.out.AddGap(g, connector.CodeNotVisible)
		}
	}
	if leftOut > 0 {
		p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	if in.Log != nil {
		in.Log.Info("ecs read", "regions", len(regions), "regions_failed", failed, "agents", len(p.out.Observations))
	}
	return p.out, nil
}

// fail records that a read stopped on err, and whether the budget is spent.
func (p *pass) fail(err error, gap string) {
	if errors.Is(err, connector.ErrBudgetSpent) {
		p.spent = true
	}
	p.out.AddGap(gap, platform.GapReason(err))
}

// region reads one region. It returns an error only when the region's clusters
// could not be listed.
func (p *pass) region(ctx context.Context, r *awsread.Client) error {
	var clusters []string
	next := ""
	complete := false
	tokens := map[string]bool{}
	for range maxPages {
		var page struct {
			ClusterARNs []string `json:"clusterArns"`
			NextToken   string   `json:"nextToken"`
		}
		in := map[string]any{"maxResults": pageSize}
		if next != "" {
			in["nextToken"] = next
		}
		if err := call(ctx, r, "ListClusters", in, &page); err != nil {
			if errors.Is(err, connector.ErrBudgetSpent) {
				p.spent = true
			}
			return err
		}
		clusters = append(clusters, page.ClusterARNs...)
		if next = page.NextToken; next == "" {
			complete = true
			break
		}
		if tokens[next] {
			break // a token seen before: the listing would never end
		}
		tokens[next] = true
	}
	if complete {
		p.out.Read++
	} else {
		p.out.AddGap(GapRegions, connector.CodeLimitReached)
	}
	definitions := map[string]map[string]containerDefinition{}
	for _, arn := range clusters {
		if p.spent || ctx.Err() != nil {
			break
		}
		m := clusterARN.FindStringSubmatch(arn)
		if m == nil {
			p.out.AddGap(GapUnrecognisedResources, connector.CodePartial)
			continue
		}
		account, cluster := m[2], m[3]
		tasks, err := p.runningTasks(ctx, r, arn)
		if err != nil {
			p.fail(err, GapClusters)
		}
		for _, t := range tasks {
			p.out.Read++
			defs, err := definition(ctx, r, t.TaskDefinitionARN, definitions)
			if err != nil {
				p.fail(err, GapClusters)
				if p.spent || ctx.Err() != nil {
					break
				}
				continue
			}
			p.task(ctx, r, account, cluster, t, defs)
		}
	}
	return nil
}

// task reports the agents among one task's containers.
func (p *pass) task(ctx context.Context, r *awsread.Client, account, cluster string, t task, defs map[string]containerDefinition) {
	workload := workloadOf(t)
	for _, ct := range t.Containers {
		// An image the definition pins is written with its digest already.
		name, _, _ := strings.Cut(ct.Image, "@")
		ref, ok := ociimage.ParseRef(name + "@" + ct.ImageDigest)
		if !ok {
			p.gaps[workloads.GapImagesWithoutDigest] = true
			continue
		}
		key := account + "/" + r.Region + "/" + cluster + "/" + workload + "/" + ref.Digest
		if p.seen[key] {
			continue // another task of the service
		}
		def := defs[ct.Name]
		signs := workloads.Signs{Declared: workloads.Declared(def.DockerLabels[workloads.AgentMark], ct.Name)}
		for _, e := range def.Environment {
			signs.ProviderKey = signs.ProviderKey || workloads.ProviderKey(e.Name)
		}
		for _, s := range def.Secrets {
			signs.ProviderKey = signs.ProviderKey || workloads.ProviderKey(s.Name)
		}
		for _, o := range t.Overrides.ContainerOverrides {
			if o.Name != ct.Name {
				continue
			}
			for _, e := range o.Environment {
				signs.ProviderKey = signs.ProviderKey || workloads.ProviderKey(e.Name)
			}
		}
		// Labels are read only from the registries the setting names. With
		// none named nothing is read and nothing is unread: the gap is for an
		// image outside the named registries, or a read that failed.
		source := ""
		if p.labels {
			if p.images.Allowed(ref) && time.Now().Before(p.labelsUntil) {
				if s, err := p.images.SourceRepo(ctx, ref); err == nil {
					source = s
				} else {
					p.gaps[workloads.GapImageLabelsUnread] = true
				}
			} else {
				p.gaps[workloads.GapImageLabelsUnread] = true
			}
		}
		signs.RepoWithAgents = source != "" && p.repos[source]
		agent, confidence := signs.Agent()
		if !agent {
			continue
		}
		p.seen[key] = true
		_, short, _ := strings.Cut(workload, "/")
		p.sightings = append(p.sightings, workloads.Sighting{
			Source:  "aws-ecs:" + account + "/" + r.Region,
			Cluster: cluster, Workload: workload, Name: short,
			Resource: workloads.Resource("aws-ecs", account, r.Region, cluster, workload, ct.Name),
			Image:    ref, SourceRepo: source,
			AgentType:  workloads.AgentType(def.DockerLabels[workloads.AgentTypeMark]),
			Confidence: confidence,
		})
	}
}

// runningTasks lists and describes a cluster's running tasks, a hundred at a
// time. On an error it returns the tasks it had, with the error.
func (p *pass) runningTasks(ctx context.Context, r *awsread.Client, cluster string) ([]task, error) {
	var arns []string
	next := ""
	complete := false
	tokens := map[string]bool{}
	for range maxPages {
		var page struct {
			TaskARNs  []string `json:"taskArns"`
			NextToken string   `json:"nextToken"`
		}
		in := map[string]any{"cluster": cluster, "desiredStatus": "RUNNING", "maxResults": pageSize}
		if next != "" {
			in["nextToken"] = next
		}
		if err := call(ctx, r, "ListTasks", in, &page); err != nil {
			return nil, err
		}
		arns = append(arns, page.TaskARNs...)
		if next = page.NextToken; next == "" {
			complete = true
			break
		}
		if tokens[next] {
			break // a token seen before: the listing would never end
		}
		tokens[next] = true
	}
	if complete {
		p.out.Read++
	} else {
		p.out.AddGap(GapClusters, connector.CodeLimitReached)
	}
	var tasks []task
	for i := 0; i < len(arns); i += pageSize {
		var described struct {
			Tasks []task `json:"tasks"`
		}
		in := map[string]any{"cluster": cluster, "tasks": arns[i:min(i+pageSize, len(arns))]}
		if err := call(ctx, r, "DescribeTasks", in, &described); err != nil {
			return tasks, err
		}
		tasks = append(tasks, described.Tasks...)
	}
	return tasks, nil
}

// definition reads a task definition's containers by name, once a pass.
func definition(ctx context.Context, r *awsread.Client, arn string, cache map[string]map[string]containerDefinition) (map[string]containerDefinition, error) {
	if defs, ok := cache[arn]; ok {
		return defs, nil
	}
	var out struct {
		TaskDefinition struct {
			ContainerDefinitions []containerDefinition `json:"containerDefinitions"`
		} `json:"taskDefinition"`
	}
	if err := call(ctx, r, "DescribeTaskDefinition", map[string]any{"taskDefinition": arn}, &out); err != nil {
		// Only a definition that is not there is gone. ECS answers a refused
		// permission, throttling and an expired token with a 400 too: those
		// are returned, and not cached, so the pass names the gap.
		if connector.IsStatus(err, http.StatusNotFound) || connector.CodeOf(err) == "ClientException" {
			cache[arn] = nil
			return nil, nil
		}
		return nil, err
	}
	defs := map[string]containerDefinition{}
	for _, d := range out.TaskDefinition.ContainerDefinitions {
		defs[d.Name] = d
	}
	cache[arn] = defs
	return defs, nil
}

// workloadOf names what runs a task: its service, or its task definition's family.
func workloadOf(t task) string {
	kind, name, _ := strings.Cut(t.Group, ":")
	if workloadName.MatchString(name) {
		switch kind {
		case "service":
			return "service/" + name
		case "family":
			return "task/" + name
		}
	}
	family := t.TaskDefinitionARN[strings.LastIndex(t.TaskDefinitionARN, "/")+1:]
	family, _, _ = strings.Cut(family, ":")
	if workloadName.MatchString(family) {
		return "task/" + family
	}
	return "task/unnamed"
}
