# Kubernetes manifests

A minimal, honest deployment: the API and the worker from one image, their
configuration split between a ConfigMap and a Secret, and probes wired to the
endpoints the binaries actually serve.

PostgreSQL and Redis are **not** included. Run them as managed services or with
an operator; a StatefulSet in an example manifest would be a worse default than
whatever your platform already provides.

```bash
kubectl create namespace analyticsport

# Secrets first: the manifests will not start without them.
kubectl -n analyticsport create secret generic analyticsport \
  --from-literal=DATABASE_URL='postgres://user:pass@host:5432/analyticsport?sslmode=require' \
  --from-literal=REDIS_URL='redis://redis:6379/0' \
  --from-literal=JWT_SECRET="$(head -c 48 /dev/urandom | base64)" \
  --from-literal=ENCRYPTION_KEY="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=S3_ACCESS_KEY='...' \
  --from-literal=S3_SECRET_KEY='...'

kubectl -n analyticsport apply -f configmap.yaml
kubectl -n analyticsport apply -f api.yaml
kubectl -n analyticsport apply -f worker.yaml
```

Notes that matter in production:

- Only the API applies migrations (`DATABASE_AUTO_MIGRATE`). The worker's
  ConfigMap sets it to `false`. Migrations take an advisory lock, so a
  concurrent start is safe, but one owner is easier to reason about.
- `TRUSTED_PROXY_CIDRS` must list your ingress controller's pod network, or
  forwarded client addresses and edge geography headers are ignored — which is
  the safe default, not a bug.
- `terminationGracePeriodSeconds` is set above each binary's shutdown timeout so
  draining actually completes.
