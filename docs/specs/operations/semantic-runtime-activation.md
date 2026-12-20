# Semantic Runtime Generations

Metis provides process-local semantic replacement through
[`Manager.Replace`](../../../app/service/runtime/manager.go). It accepts a
validated, single-Project manifest, its content digest, and an expected generation.
It is an embedding API. There is no public runtime administration HTTP endpoint
or persistent generation history. An optional private Unix socket is described below.

## Project generations

Each registered Project owns an independent immutable `Generation`: a
`SemanticManifest`, `SemanticGraph`, discovery index, and semantic services.
A Runtime can host multiple Projects. A Project may reference one DataSource;
semantic generations and database connections have separate lifetimes.

The Manager builds a complete replacement before exposing it. Replacement
requires authorization for the `activate` action and an exact expected
Project generation. Invalid input, construction failure, cancellation, or a
stale expected generation leaves the current generation unchanged. A successful
swap advances only that Project's generation.

Execution resources remain process-owned: Runner, DataSource runtimes,
connection pools, secret resolution, and admission state are reused across
semantic replacements. Replacing semantics does not reconfigure connections.
The caller owns validation and retention of source material passed to `Replace`.

## Request consistency

`Manager.Pin(ctx)` installs a lazy request-local cache. The first access to a
Project captures its generation; subsequent operations on that Project in the
same scope use that generation even if replacement occurs concurrently.
A request can capture different Projects independently. There is no
cross-Project transactional snapshot or deployment-wide generation counter.

Re-pinning with the same Manager preserves the existing scope. Pinning a context
with a different Manager creates a new scope owned by that Manager and leaves
the parent context unchanged. This prevents one embedded Runtime from resolving
another Runtime's semantic state.

`Current(projectID)` returns the current Project generation. Embedders should
capture it once for a logical operation, or use `Pin` and `FromContext`.
The legacy service fields on `bootstrap.Runtime` describe the cold-bootstrap
generation; reload-aware integrations use `Generations`.

## Verification

[`manager_test.go`](../../../app/service/runtime/manager_test.go) covers
replacement preconditions, generation isolation, failed builds, and request
pinning, including contexts crossing Manager instances. Source loading is
described in [semantic source authoring](../semantic/asset-authoring-lifecycle.md).

## Optional private activation transport

`metis serve` can bind a separate same-host Unix socket. Configure
`METIS_ACTIVATION_SOCKET` (absolute path in a directory without other-user
access), `METIS_ACTIVATION_PROJECT` and `METIS_ACTIVATION_TOKEN` (dedicated, at
least 32 characters, never the public query key). All three can be omitted
to keep activation disabled. A shared group may connect to the socket; share
the token only with the one trusted service for this Project.

- `GET /v1/model?project=<bound-project>` returns the active source digest and
  generation with a strong ETag. Both operations require the activation token.
- `PUT` to the same path takes `If-Match` and an exact
  `{"files":[{"path":"model.ossie.yaml","content":"..."}]}` payload.
  The host keeps the Project's existing policy/configuration and datasource;
  the caller can only provide Ossie files. Core assembles and validates the
  files before replacing the active generation. A failed validation or stale
  expected generation leaves the active model untouched. Rollback submits the
  relevant earlier files using the latest observed ETag.
- Old ETags are invalid after restart. Core starts from the configured bootstrap
  model after restart; this socket is not a durable release store and does
  not provide a cluster-wide atomic switch.

Do not put this handler on Core's public HTTP or MCP listener.
