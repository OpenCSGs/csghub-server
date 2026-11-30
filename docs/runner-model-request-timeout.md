# Model and Space request timeout

Runner sets `spec.template.spec.timeoutSeconds` to **3600 seconds** on Knative
services for model repositories (serverless and dedicated inference) and Spaces
in CE, EE and SaaS. PD-disaggregated and multi-host inference Knative nginx
proxies inherit the same model timeout in EE/SaaS through the shared service
generator. This bounds the complete request, including streamed responses.

Override the default in the **Runner process** environment:

```sh
STARHUB_SERVER_MODEL_REQUEST_TIMEOUT_SECONDS=1800
STARHUB_SERVER_SPACE_REQUEST_TIMEOUT_SECONDS=3600
```

The model setting covers ordinary inference, PD and multi-host proxies. The
Space setting is independent, including legacy requests with an empty RepoType
and DeployType=SpaceType. Unset, zero or negative values resolve to 3600 seconds. This is distinct from
`STARHUB_SERVER_MODEL_DEPLOY_TIMEOUT_IN_MINUTES`, which controls deployment
readiness. A vLLM environment variable or engine argument cannot change the
Knative queue-proxy request timeout. There is no new admin-panel field in this change.

## Rollout requirements

- Before creating model or Space revisions, ensure each target cluster's Knative
  `config-defaults` ConfigMap permits the configured value through
  `max-revision-timeout-seconds`. A lower cluster maximum rejects the revision;
  Runner does not modify cluster policy or silently clamp the request timeout.
- When increasing that maximum, check the Activator's
  `terminationGracePeriodSeconds` as described in the Knative documentation.
- Coordinate outer proxy and API-client deadlines, allowing time for the final
  SSE usage event and `[DONE]` marker.
- Existing revisions are not rewritten by deploying this Runner change alone.
  Recreate the model or Space service through the normal deployment workflow, or explicitly
  patch its KService timeout. Unrelated updates that retain an existing template
  do not apply this new default. Confirm the new Ready revision's
  `spec.timeoutSeconds` and routed traffic.
- Verify a real stream longer than 300 seconds finishes normally with usage and
  `[DONE]`; do not treat HTTP 200 alone as successful completion.

Reference: https://knative.dev/docs/serving/configuration/config-defaults/

PD/multi-host nginx read/send timeouts and health-probe deadlines are separate
settings and are not changed by this request-timeout configuration.
