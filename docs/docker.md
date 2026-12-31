# Run with Docker

This page is for people who want to run Trustabl Discover in a container. The image has everything the code scan needs, so there is nothing else to install.

```text
ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

It runs on Linux on Intel and ARM (`linux/amd64` and `linux/arm64`), and on Docker Desktop. Name the version you want: there is no `latest` tag before the first full release.

## Scan a repo

In the repo, on Linux or macOS:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

On Windows, in PowerShell:

```powershell
docker run --rm -v "${PWD}:/work" ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

The report goes to `trustabl-discover-report` in the repo. `--user` runs the container as you, so that the report is yours and the folder can be written to. What you add after the image name goes to `discover`, such as `--fail-on high`. [run.md](run.md) has every flag and the exit codes.

## Scan an organization and connected sources

A container has no OS keychain, so a credential comes from a variable named `TRUSTABL_<ID>_<FIELD>`. `-e` with only the name passes the value from your shell, which keeps it off the command line:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -e TRUSTABL_GITHUB_TOKEN \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4 --org github:acme
```

To see first whether the credential works, put `connections` after the image name: `connections --org github:acme`. This needs an image newer than `1.0.0-alpha.4`.

The HTML report names the variables of each source that is not set up. Each source's page in [connectors](connectors/README.md) lists them all and the least permissions it needs. When a variable names a file, such as a kubeconfig, mount the file too and give its path inside the container. The two AWS sources take no credential: they read with an [IAM role](#read-aws-with-an-iam-role).

## What differs in a container

- **No machine scan.** A container cannot see the machine it runs on, so the image adds `--no-endpoint` to the run. To scan a machine, run the program on it.
- **No stored credentials.** `connect` needs a terminal and a keychain. Use variables.
- **No keychain for the key of `--pseudonymize`.** The run keeps it in `/state`. Put a volume there, or pass the key in `TRUSTABL_PSEUDONYM_KEY`, to get the same stand-ins in the next run. See [pseudonymize.md](pseudonymize.md).
- **AWS with an IAM role only.** The sources `cloud-ecs` and `bedrock-agentcore` use the role of the task, pod or instance the image runs on. See below.

## Read AWS with an IAM role

The image reads AWS with the IAM role of the ECS task, EKS pod or EC2 instance it runs on. It asks for no AWS credential.

This needs an image newer than `1.0.0-alpha.2`. That one reads with a role too, but it does not refuse a key.

1. Make a role with the permissions on the source's page: [cloud-ecs](connectors/cloud-ecs.md#least-permissions), [bedrock-agentcore](connectors/bedrock-agentcore.md#least-permissions).
2. Give the role to the place where the image runs:
   - On ECS, name it in the task definition, as `taskRoleArn`.
   - On EKS, link it to the pod's service account, with EKS Pod Identity or IAM roles for service accounts.
   - On EC2, give it to the instance. For containers, AWS suggests a metadata [hop limit](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-retrieval.html) of 2.
3. Name the regions to read, in `TRUSTABL_CLOUD_ECS_REGIONS` or `TRUSTABL_BEDROCK_AGENTCORE_REGIONS`.

In an ECS task definition:

```json
{
  "taskRoleArn": "arn:aws:iam::123456789012:role/trustabl-discover",
  "containerDefinitions": [
    {
      "name": "trustabl-discover",
      "image": "ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4",
      "command": ["--only", "cloud-ecs"],
      "environment": [{ "name": "TRUSTABL_CLOUD_ECS_REGIONS", "value": "us-east-1" }]
    }
  ]
}
```

These are only the parts that matter for the role. The report goes to `/work` in the container, so mount a volume there to keep it.

To read another account, name a role there in `TRUSTABL_CLOUD_ECS_ROLE_ARN` or `TRUSTABL_BEDROCK_AGENTCORE_ROLE_ARN`. The image's own role must be allowed to assume it.

An access key or a profile is never used, whether a variable or a mounted file gives it. A source that is given one does not run, and the run and `connections` say what to take away. No setting changes this.

## Keep ids between runs

A new container starts with no [state](state.md), so ids and first-seen dates start fresh too, and no run can say what changed since the last one. The image keeps its state in `/state`. To keep it, put a volume there, and run as the same user each time:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -v trustabl-discover-state:/state \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

## The detection rules

The code scan uses the Trustabl Analyzer, and the image holds the Analyzer's rules from the day it was built. They are good for 30 days. After that, a run first gets the current ones from the project's [rule releases](https://github.com/trustabl/agent-reliability-rules/releases) on GitHub and keeps them in `/state`. This is the only call the image adds to what Discover does by itself.

When it cannot get them, it says so and goes on with the old ones. The code scan is then read in part, so a run that reads nothing else exits 5.

## Lock it down

The image never needs root: without `--user`, it runs as user 65532. It also runs with a read-only file system, no capabilities and no way to gain any:

```sh
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp --tmpfs /state --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

## What the image holds

- The `discover` program from the release's own Linux archive.
- The [Trustabl Analyzer](https://github.com/trustabl/agent-reliability-analyzer), from its own image, and its rules.
- Alpine Linux with `git`. These packages are unchanged. [Alpine's package list](https://pkgs.alpinelinux.org/packages) has their licenses and source.

[verifying-releases.md](verifying-releases.md#check-the-docker-image) shows how to check that this project built the image.
