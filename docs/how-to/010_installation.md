# Installations

`ibdm` can be installed in different ways, you can choose the one that better fits your needs and
the operating system you are using:

- [Go](#go)
- [Container Image](#container-image)

Whatever the way, `ibdm` is configured by a JSON configuration document: see
[The Configuration Document](#the-configuration-document) below.

## Go

If you have [Golang] installed with version 1.27 or later in your system and you have the `$GOPATH`env
set, you can install `ibdm` like this:

```sh
go install github.com/mia-platform/ibdm@main
```

Or like this if the `install` command is not available

```sh
go get -u github.com/mia-platform/ibdm@main
```

## Container Image

The container image is published as `ghcr.io/mia-platform/ibdm` and `docker.io/miaplatform/ibdm`,
tagged with the release version. The image holds the `ibdm` binary in `/usr/local/bin` and runs as
the user `1000`: name the `ibdm` command explicitly when you start a container, and give the user
`1000` read access to every file you mount.

### Docker

Mount the configuration document at `/etc/ibdm/config.json`, the path `ibdm` reads when `--config`
is not given, and pass the secrets the document references as environment variables:

```sh
docker run --rm \
  --volume "$PWD/config.json:/etc/ibdm/config.json:ro" \
  --env GITLAB_TOKEN \
  ghcr.io/mia-platform/ibdm:<version> \
  ibdm sync --config /etc/ibdm/config.json
```

The `--env GITLAB_TOKEN` option copies the variable from your shell into the container, where the
document reads it with `{"type": "env", "key": "GITLAB_TOKEN"}`. In run mode, also publish the port
of the HTTP server, `3000` by default, with `--publish 3000:3000`.

### Kubernetes

Keep the configuration document in a ConfigMap, or in a Secret when it holds secret values, and
mount it at `/etc/ibdm/config.json`. The secrets the document references can come from environment
variables, from mounted files, or both. The document below reads the GitLab token from a variable
and the Catalog client secret from a file:

```json
{
  "version": 1,
  "source": {
    "type": "gitlab",
    "connection": {
      "authMethod": "pat",
      "parameters": {
        "base-url": "https://gitlab.example.com"
      },
      "secrets": {
        "token": {"type": "env", "key": "GITLAB_TOKEN"}
      }
    }
  },
  "mappings": {
    "include": ["all"]
  },
  "destination": {
    "type": "catalog",
    "endpoint": "https://catalog.example.com/api/publish",
    "auth": {
      "method": "clientCredentials",
      "clientId": "ibdm-gitlab",
      "clientSecret": {"type": "file", "path": "/etc/ibdm/secrets/catalog-client-secret"}
    }
  }
}
```

A CronJob that runs a sync of that document every hour:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: ibdm-gitlab
data:
  # the document above, as it is
  config.json: |
    {
      ...
    }
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: ibdm-gitlab-sync
spec:
  schedule: "0 * * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: ibdm
              image: ghcr.io/mia-platform/ibdm:<version>
              command: ["ibdm"]
              args: ["sync", "--config", "/etc/ibdm/config.json"]
              env:
                - name: GITLAB_TOKEN
                  valueFrom:
                    secretKeyRef:
                      name: ibdm-gitlab-credentials
                      key: gitlab-token
              volumeMounts:
                - name: config
                  mountPath: /etc/ibdm
                  readOnly: true
                - name: secrets
                  mountPath: /etc/ibdm/secrets
                  readOnly: true
          volumes:
            - name: config
              configMap:
                name: ibdm-gitlab
            - name: secrets
              secret:
                secretName: ibdm-gitlab-credentials
                items:
                  - key: catalog-client-secret
                    path: catalog-client-secret
```

For run mode, use a Deployment with `args: ["run", "--config", "/etc/ibdm/config.json"]` and expose
the port of the HTTP server, `3000` by default, with a Service. The server answers the health checks
on `/-/healthz` and `/-/ready`. Read [Stopping `ibdm`](../explanation/30_stopping-ibdm.md) before
choosing the `terminationGracePeriodSeconds` of the pod.

## The Configuration Document

`ibdm run` and `ibdm sync` read one JSON document that selects the integration and configures it,
the mappings, the destination, the HTTP server of run mode and the log level:

```sh
ibdm sync --config config.json
ibdm run --config config.json
```

Without `--config`, `ibdm` reads `/etc/ibdm/config.json`; `--config -` reads the standard input.

Check a document before running it:

```sh
# check the document for every mode the integration supports
ibdm config validate --config config.json

# check it for run mode only
ibdm config validate --config config.json --mode run

# check its structure on a machine where the secrets it references are not available
ibdm config validate --config config.json --schema-only
```

`ibdm config schema` prints the JSON Schema of the document: save it and point your editor at it to
get completion and checks while you write the document.

Every field is described in the [Configuration Document reference](../reference/30_configuration.md).
The how-to page of each integration lists the fields of its `source` block, with a complete example.
If you configured an earlier version of `ibdm` with environment variables and flags, see
[Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

[Golang]: https://go.dev/
