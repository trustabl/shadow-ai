# Kubernetes

Source id `cluster-kubernetes`. Fills: found. Mode: snapshot.

**Live-tested on 2026-12-17 against a self-hosted cluster.** The live check ran against a kind cluster (Kubernetes 1.37, containerd) both ways: a kubeconfig with a client certificate, and a service account token that may only list pods and jobs. It covered annotated agents, a model provider's key in a Deployment, the runs of a cron job, images loaded onto the node, and an agent pod that never started. Reading image labels from a registry was not part of it. Its tests also run against a fake server built from the vendor's documented API. If you run it on another cluster, please [send feedback](#feedback).

It lists the pods of one cluster through the cluster's API and reports each agent among their containers. An agent is named by its container in its workload, as `resource:kubernetes:<cluster>/<namespace>/<workload>/<container>`, so a new image for that container is still the same agent. The image's digest links the agent to the code it was built from. It runs in phase 2, after the repo sources, because one sign of an agent is an image built from a repo where agents were found. Replicas of one workload are one sighting. Where a workload runs more than one agent, each shows with its container's name added, such as `crew/planner`.

A container is reported as an agent when any of these is true:

- Its pod has the annotation `trustabl.ai/agent` set to `true` or to a comma-separated list of container names (confidence 100). Known sidecars such as `istio-proxy` are not counted under `true`. The annotation `trustabl.ai/agent-type` set to `mcp_server` makes it an MCP server.
- Its image was built from a repo with an agent in its code (confidence 90). The run finds the agent through a source such as GitHub, or in a repo you give it with `--repo`. An agent that a workflow of the repo starts does not count: it runs in CI and is not in the image. This needs the `registries` setting.
- It is handed a model provider's key by name in an environment variable, from a fixed list of names such as `OPENAI_API_KEY` (confidence 70). The value is never read.

## What it reads

- `GET /apis/batch/v1/jobs`: 500 per page. Keeps only the job name, its namespace and whether a CronJob owns it, so a cron job's pods get the cron job's name.
- `GET /api/v1/pods`: 500 per page, all namespaces. Keeps pods that are Running or Pending: name, namespace, owner kinds and names, the `pod-template-hash` label, the two `trustabl.ai` annotations, each container's name, image and the names of its environment variables, and each running container's image and image id (the digest). An image loaded onto the node rather than pulled from a registry (kind, minikube, an air-gapped import) has a bare digest for its id, the image's id on that node: the connector names the agent by it, takes the image's name from the runtime or else the pod, and reads no labels for it, since no registry serves that digest.
- Image labels, only from registries you list: the registry's anonymous pull API reads an image's manifest and config for the label `org.opencontainers.image.source` (or `org.label-schema.vcs-url`).

The cluster returns whole pods. The connector decodes only the fields above, so environment values and other labels and annotations are dropped.

## Set it up

You need a cluster API server this machine can reach, named in one of two ways: its address (`api_url`) with a `token_file`, or a `kubeconfig`. Do not mix them: setting `kubeconfig` with `api_url`, `token_file` or `ca_file` is refused.

A kubeconfig that is already on the machine needs no variable, and neither does the service account of the pod Discover runs in. What you set is used in place of what was found: with an address and a token file set, the kubeconfig on the machine is left out. Set `context` alone to read another context of the kubeconfig that was found. `trustabl-discover doctor` says whether the source is set up, and if not, what is missing. It does not call the cluster.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| api_url | `TRUSTABL_CLUSTER_KUBERNETES_API_URL` | with token_file | The API server address, for example `https://k8s.corp.test:6443`. |
| token_file | `TRUSTABL_CLUSTER_KUBERNETES_TOKEN_FILE` | with api_url | A file holding a bearer token. Read into memory each run. |
| ca_file | `TRUSTABL_CLUSTER_KUBERNETES_CA_FILE` | no | The cluster's certificate authority, when it is not a system one. |
| kubeconfig | `TRUSTABL_CLUSTER_KUBERNETES_KUBECONFIG` | in place of api_url and token_file | Path to a kubeconfig file. |
| context | `TRUSTABL_CLUSTER_KUBERNETES_CONTEXT` | no | The context in it. The file's current context is used if unset. |
| name | `TRUSTABL_CLUSTER_KUBERNETES_NAME` | no | A cluster name (lowercase letters, digits, dots, dashes). Taken from the kubeconfig cluster or the API host if unset. |
| registries | `TRUSTABL_CLUSTER_KUBERNETES_REGISTRIES` | no | Comma-separated registries whose image labels may be read, each by its host with no path: `ghcr.io`, not `ghcr.io/acme`. With none, no label is read. |

There is no credential field: the token, key and certificate stay in your files. In kubeconfig mode the login must be a token, a token file or a client certificate. The connector refuses a kubeconfig whose user logs in through a command (`exec` or `auth-provider`), by a password, or with TLS verification turned off. It never runs a command. The kubeconfigs of Amazon EKS and Google GKE log in through a command, so there set the address and a token file, for a service account with the [least permissions](#least-permissions).

Detect reads files only and calls no cluster. It uses the first file of `KUBECONFIG`, else `~/.kube/config` (its current context), else a pod's service account (when `KUBERNETES_SERVICE_HOST` and `KUBERNETES_SERVICE_PORT` are set and the account's token and CA files are readable). When a kubeconfig has contexts and no current one, set `context` to the one to read.

## Least permissions

An account that may list pods in every namespace (`/api/v1/pods`), and jobs (`/apis/batch/v1/jobs`) if you want cron jobs named, and nothing else. A broader account adds nothing the connector uses. If the jobs listing fails (for example the account may not list jobs), the connector goes on and names the gap `cron-jobs-unnamed`. The code does not refuse or warn on a broader account.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /apis/batch/v1/jobs` | ceil(J / 500), at least 1 | J is the jobs in the cluster. |
| `GET /api/v1/pods` | ceil(P / 500), at least 1 | P is the pods in the cluster. |
| Registry reads | per distinct image digest in a listed registry: 2 to 5 | Manifest and config (2). When the registry answers the first manifest request with 401 and asks for a token, add the token request and the manifest again (2 more in all, with the config reusing the token). An image that is an index adds one more manifest. Each redirect (for example to a storage host) adds a request, at most 5 followed per fetch. Not at all with no `registries`. The code sets no path template for these requests, so the request log shows each path segment as `{}`. |

Total: max(1, ceil(J / 500)) + max(1, ceil(P / 500)) + registry reads. A listing stops at 2,000 pages. The request budgets are the default 10,000 each for the `kubernetes` API and for the `registry` API (the connector sets none). Image label reading stops after 2 minutes, and later images go unlinked. A digest whose read failed is not asked again for 10 minutes. A pass stops after 10 minutes.

## Audit events

The connector only lists jobs and pods with the token or certificate you gave it, and may send anonymous pull requests to the registries you list and to the token service each one names. It sends no write. Whether your cluster's audit log records these list calls depends on its audit policy, which is not verified here. Check your cluster's audit log after a first run.

## What it cannot see

- `agents-without-signs`: a workload that runs an agent but carries none of the signs above is not seen. Always named.
- `cron-jobs-unnamed`: the jobs listing failed or was cut short (for example the account may not list jobs), so a cron job's pods are named by their job, which changes on every run.
- `pods`: the pod listing stopped before its end (an error after some pods were read, a repeated continue token, or the page cap). An error before any pod was read fails the run instead.
- `image-labels-unread`: you listed registries, and an image's registry is not one of them, or its labels could not be read, or the label time ran out, or its container has not started yet.
- `images-without-digest`: a container runs an image with no digest to name it, or a container that shows a sign of an agent has not started yet (for example one not scheduled, or one whose image cannot be pulled), so it has no image id.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback cluster-kubernetes`. It writes `./trustabl-discover-feedback/cluster-kubernetes-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
