# Run with Docker

This page is for people who want to run Trustabl Discover in a container. The image has everything the code scan needs, so there is nothing else to install.

```text
ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1
```

It runs on Linux on Intel and ARM (`linux/amd64` and `linux/arm64`), and on Docker Desktop. Name the version you want: there is no `latest` tag before the first full release.

## Scan a repo

In the repo, on Linux or macOS:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1
```

On Windows, in PowerShell:

```powershell
docker run --rm -v "${PWD}:/work" ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1
```

The report goes to `trustabl-discover-report` in the repo. `--user` runs the container as you, so that the report is yours and the folder can be written to. What you add after the image name goes to `trustabl-discover`, such as `--fail-on high`. [run.md](run.md) has every flag and the exit codes.

## Scan an organization and connected sources

A container has no OS keychain, so every credential comes from a variable named `TRUSTABL_<ID>_<FIELD>`. `-e` with only the name passes the value from your shell, which keeps it off the command line:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -e TRUSTABL_GITHUB_TOKEN \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1 --org github:acme
```

Each source's page in [connectors](connectors/README.md) lists its variables and the least permissions it needs. When a variable names a file, such as a kubeconfig, mount the file too and give its path inside the container.

## What differs in a container

- **No machine scan.** A container cannot see the machine it runs on, so the image adds `--no-endpoint` to the run. To scan a machine, run the program on it.
- **No stored credentials.** `connect` needs a terminal and a keychain. Use variables.
- **AWS needs no key after `1.0.0-alpha.1`.** In a later release, the sources `cloud-ecs` and `bedrock-agentcore` can use the role of the task or pod they run in. See below. `1.0.0-alpha.1` needs an access key.

## Use a task or pod role on AWS

This needs a release after `1.0.0-alpha.1`. With `1.0.0-alpha.1`, set an access key instead: the source's page lists the variables.

Give the ECS task or EKS pod a role with the permissions on the source's page ([cloud-ecs](connectors/cloud-ecs.md#least-permissions), [bedrock-agentcore](connectors/bedrock-agentcore.md#least-permissions)), and name the regions to read. In an ECS task definition:

```json
{
  "taskRoleArn": "arn:aws:iam::123456789012:role/trustabl-discover",
  "containerDefinitions": [
    {
      "name": "trustabl-discover",
      "image": "ghcr.io/trustabl/trustabl-discover:VERSION",
      "command": ["--only", "cloud-ecs"],
      "environment": [{ "name": "TRUSTABL_CLOUD_ECS_REGIONS", "value": "us-east-1" }]
    }
  ]
}
```

Replace `VERSION` with a [release](https://github.com/trustabl/shadow-ai/releases) after `1.0.0-alpha.1`, without the `v`. These are only the parts that matter for the role. In a pod, set the same variable. The report goes to `/work` in the container, so mount a volume there to keep it. [credentials.md](credentials.md#roles-on-aws) says when a role is used.

## Keep ids between runs

A new container starts with no [state](state.md), so ids and first-seen dates start fresh too. The image keeps its state in `/state`. To keep it, put a volume there, and run as the same user each time:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -v trustabl-discover-state:/state \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1
```

## The detection rules

The code scan uses the Trustabl Analyzer, and the image holds the Analyzer's rules from the day it was built. They are good for 30 days. After that, a run first gets the current ones from the project's [rule releases](https://github.com/trustabl/agent-reliability-rules/releases) on GitHub and keeps them in `/state`. This is the only call the image adds to what Discover does by itself.

When it cannot get them, it says so and goes on with the old ones. The code scan is then read in part, so a run that reads nothing else exits 5.

## Lock it down

The image never needs root: without `--user`, it runs as user 65532. It also runs with a read-only file system, no capabilities and no way to gain any:

```sh
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp --tmpfs /state --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.1
```

## What the image holds

- The `trustabl-discover` program from the release's own Linux archive.
- The [Trustabl Analyzer](https://github.com/trustabl/agent-reliability-analyzer), from its own image, and its rules.
- Alpine Linux with `git`. These packages are unchanged. [Alpine's package list](https://pkgs.alpinelinux.org/packages) has their licenses and source.

[verifying-releases.md](verifying-releases.md#check-the-docker-image) shows how to check that this project built the image.
