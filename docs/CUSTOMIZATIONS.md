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

Domestic Zhipu and OpenAI-compatible API-key accounts using `open.bigmodel.cn`
read the structured upstream `error.code`. For HTTP 429 codes 1302 and 1303,
the gateway uses `Retry-After` or the configured fallback. Delays under 60
seconds stay in the running gateway, keeping the account in the Redis
scheduler bucket during outbox rebuilds. Longer delays are persisted.
429 codes 1305 (model congestion) and 1234 (transient network error) allow
the current request to switch accounts without cooling the account.

Quota codes 1308, 1310 and 1316–1321 use the reset in the response. Timestamps
without an offset use UTC+8. Without a future timestamp, native Coding Plan
accounts use their available quota snapshot, otherwise the pause is 30 minutes.
Code 1309 pauses an expired plan for 30 minutes. Code 1113 uses the balance
cooldown (20 minutes by default). These durable signals also apply to upstream
errors such as HTTP 400, 500 and 502. The managed gateway can retry a 400
carrying one of these account exhaustion codes on another account. After topping
up or renewing, the operator can clear the pause with account recovery.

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

## Native Codex token workspace

`/codex-tokens` is an authenticated self-service route shared by users and the administrator's personal navigation. It reuses the native layout, Select, Toggle, StatCard, BaseDialog, icons, quota cards and toast store. `frontend/src/api/codexHub.ts` uses the existing JWT/refresh interceptors with an empty baseURL for `/glm-status/api/codex-token/*`; raw JSON remains unwrapped and API errors retain message. OAuth refresh credentials are never accepted by the import adapter. The production baseline is c17f2a28a67cd47cddc6561a798f7f59110178ed; auto-routing and Astra backend code are unchanged. All verification/build work runs on the independent release-builder.

Codex token navigation is hidden until a user-scoped access probe confirms an assignment or pending request; administrators have immediate access. Unassigned users opening the route are redirected to /dashboard. Identity changes invalidate cached results and discard stale requests.
