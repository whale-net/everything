# leaflab-device-api — Production Deployment

> Read this when wiring or verifying the public deployment. The chart is produced by the release pipeline (`release_app` in `BUILD.bazel`); cluster-side objects live in the argok8s repo.

**Public hostname (recorded for the argok8s `jwks_url` task):** `device.leaflab.whalenet.dev`
**JWKS URL:** `https://device.leaflab.whalenet.dev/.well-known/jwks.json`

## Ingress and TLS

- Host and TLS secret come from `release_app` (`ingress_host`, `ingress_tls_secret = leaflab-device-api-tls`).
- The certificate must be issued by cert-manager with Let's Encrypt and an **RSA** key so the chain ends at ISRG Root X1 (boards pin only X1 + YR). On the ingress/Certificate:
  - `cert-manager.io/cluster-issuer: <letsencrypt-prod issuer>`
  - `cert-manager.io/private-key-algorithm: RSA` (Certificate form: `spec.privateKey.algorithm: RSA`, `size: 2048`)
- The common RabbitMQ cluster must be able to reach the hostname over HTTPS (egress/DNS) to fetch the JWKS.

## OpenBao transit key and policy

```sh
bao secrets enable transit   # if not already mounted
bao write -f transit/keys/leaflab-mqtt-jwt type=ecdsa-p256
# retain old versions >= 24h after rotation (broker logins live 24h)
bao write transit/keys/leaflab-mqtt-jwt/config min_decryption_version=1 min_available_version=1
```

Rotate with `bao write -f transit/keys/leaflab-mqtt-jwt/rotate`; raise `min_available_version` only for versions older than 24h.

Policy `leaflab-device-api`:

```hcl
path "transit/sign/leaflab-mqtt-jwt"  { capabilities = ["update"] }
path "transit/keys/leaflab-mqtt-jwt"  { capabilities = ["read"] }
```

Bind it to the service's auth (Kubernetes auth role for the `leaflab-device-api` service account, or a token in `OPENBAO_TOKEN`) and set `OPENBAO_ADDR` on the deployment. See [ENV.md](ENV.md).

## Verify

```sh
curl -fsS https://device.leaflab.whalenet.dev/.well-known/jwks.json | jq '.keys | length'
openssl s_client -connect device.leaflab.whalenet.dev:443 -showcerts </dev/null | grep -E 'i:|s:'   # chain ends at ISRG Root X1
```

In Grafana (Tempo), search service `leaflab-device-api` for request spans.
