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

The `transit` mount, the `leaflab-mqtt-jwt` key (`ecdsa-p256`), the policy and the
Kubernetes-auth role are declared in argok8s (`services/openbao/opentofu`) and
applied through Atlantis. The policy grants only:

```hcl
path "transit/sign/leaflab-mqtt-jwt/sha2-256" { capabilities = ["update"] }
path "transit/keys/leaflab-mqtt-jwt"          { capabilities = ["read"] }
```

On the deployment set `OPENBAO_ADDR` and `OPENBAO_K8S_ROLE`. See [ENV.md](ENV.md).

Rotating the key is an operator action (`bao write -f transit/keys/leaflab-mqtt-jwt/rotate`).
Keep old versions for at least 24h, the lifetime of a broker login.

## Verify

```sh
curl -fsS https://device.leaflab.whalenet.dev/.well-known/jwks.json | jq '.keys | length'
openssl s_client -connect device.leaflab.whalenet.dev:443 -showcerts </dev/null | grep -E 'i:|s:'   # chain ends at ISRG Root X1
```

In Grafana (Tempo), search service `leaflab-device-api` for request spans.
