# Contributing

## Workflow

1. Branch from `main`: `feat/<scope>-<description>`, `fix/...`, `docs/...`.
2. Use Conventional Commits: `feat(control): ...`, `fix(telemetry): ...`.
3. Before opening a PR, run:

   ```bash
   make lint test test-race test-integration
   make proto-lint      # if you touched proto files
   ```

4. The PR says clearly what the problem is, how it is solved, how it was tested, and whether it affects safety or security.

## Rules

- **The contracts are the source of truth.** Every API or URP change starts in `proto/`. `buf breaking` must pass, or an ADR explains why not.
- **Changes touching control or safety** (`services/control`, `edge/agent`, `edge/adapters/*`, `urp/frames.go`) need:
  - regression tests (unit and an e2e scenario),
  - an independent reviewer,
  - an update to `docs/SAFETY_BOUNDARY.md`.
- **No service reads another service's schema.** Share data through the read models on NATS.
- **Every handler** calls `auth.Require` first, plus `fleetview.Authorize` for robot resources.
- **Every state-changing action** writes an `auditlog.Entry`, including refusals.
- **Never commit secrets.** Only `.env.example` with dev values is committed.
- **Never edit** `backend/gen/` or `frontend/src/gen/` by hand.
- Code, comments and documentation are written in English.

## Definition of Done

- [ ] The code runs and is documented.
- [ ] The relevant unit, integration and e2e tests pass.
- [ ] API, schema, ADRs and docs are updated.
- [ ] Permissions, command expiry and error paths are checked according to the risk.
- [ ] Schema changes come with a migration (forward-only).
