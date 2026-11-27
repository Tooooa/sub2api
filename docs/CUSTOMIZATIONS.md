# Repository customizations

This deployment follows `origin/dev` and intentionally keeps four local
operational extensions:

1. **Blue-green deployment**
   - `deploy/blue-green-deploy.sh`
   - `deploy/BLUE_GREEN.md`
   - `deploy/tests/blue-green-deploy-test.sh`
2. **Automatic low-balance recharge**
   - `deploy/sub2api-auto-recharge.py`
   - `deploy/sub2api-auto-recharge.service`
   - `deploy/sub2api-auto-recharge.timer`
   - `deploy/tests/test-auto-recharge-runtime.py`
3. **Cockpit token synchronization**
   - `tools/cockpit-token-sync/`
   - the minimal account/quota service integration required by that syncer

4. **AI log capture and archival** (explicitly enabled deployment feature)
   - `backend/internal/pkg/ailog/` and gateway/transport capture hooks
   - `tools/ai-log-pipeline/` and `deploy/AI_LOGGING.md`
   - Durable bounded source spool, Kafka delivery and cleaned HDD archive

Upstream remains the default for image model routing, model defaults, migrations,
API behavior, and normal CI workflows. The production image currently uses upstream's
`gpt-5.6-luna` Responses driver for the `gpt-image-2` image tool, with
`SUB2API_IMAGES_MAIN_MODEL` available as the upstream-provided override.

The following are deliberately not part of this customization layer:

- the former retry-count change from 5 to 10;
- account-specific operational skills;
- a repository-scheduled production auto-deploy workflow.

## BigModel error handling

OpenAI-compatible API-key accounts pointing to `open.bigmodel.cn` use
BigModel's business codes in HTTP 429 responses. Codes 1302 and 1305 use
`Retry-After` when available and the configured short rate-limit cooldown
otherwise. Exhausted-quota codes 1308, 1310 and 1316–1321 pause scheduling
until the reset time in the response, interpreting timestamps without an
offset as UTC+8. A missing or expired reset time triggers a 30-minute pause.
Code 1113 uses the existing balance cooldown, which defaults to 20 minutes.
After topping up, use the account's recovery action to clear the pause early.

## Updating from upstream

1. Fetch and integrate the latest `origin/dev` in an isolated worktree.
2. Resolve conflicts by preserving the four extensions above.
3. Run the blue-green, recharge, Cockpit sync, and relevant Go test suites.
4. Build a `linux/amd64` image in CI or on a separate build host.
5. Back up production, then deploy the prebuilt image with the blue-green
   script and verify public health plus a real feature smoke test.

Never build source code or container images on the Los Angeles production
server. A Codex heartbeat may periodically inspect upstream and recommend an
update, but it must not deploy without explicit confirmation.
