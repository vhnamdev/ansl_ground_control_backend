# Phase E configuration API rollout

Prepared on 2026-11-25 KST. The user subsequently explicitly approved this Fleet-only activation; it completed at approximately 13:09 KST. See [actual results](../reports/2026-11-25-configuration-api-activation.md). The procedure below records the reviewed scope; future deployments still require appropriate authorization.

## Verified candidate

- Image: `orgcs/server:configuration-e-2863cb91085e`
- Image ID: `sha256:ac31241e49b4a0c8201ab5eda7f0c1b7c945055e86e819afaad7a2b0aa4401db`
- Previous Fleet image: `sha256:7f66b47d234738cf569c62afc55ae78c125eccf8dc39f59fdfc133eee17d1f6b`
- Candidate manifest: `/tmp/ansl-configuration-api-candidate.json`
- Prepared override: `/tmp/ansl-configuration-api-fleet.override.yml`
- Rollback override: `/tmp/ansl-configuration-api-fleet.rollback.yml`

The candidate contains the current backend working tree, including prior uncommitted security and capability changes. It is not an E-only patch. Unit/race/vet/format/build and isolated configuration HTTP/database tests passed; this does not certify hardware behavior.

## Before activation

1. Obtain approval for replacing only Fleet and applying migration 0005. Do not restart the NUC or send robot commands.
2. Verify that the candidate tag still resolves to the image ID above. Revalidate the Compose override and compare environment values without printing secrets.
3. Back up the Fleet schema/database using the existing database backup procedure immediately before activation. Keep the backup protected and verify its restore readability. Record the current image/container IDs and applied Fleet migrations.
4. Check service health and active operators. Fleet's process also hosts `users`; replacing it briefly interrupts Fleet/users RPCs and Fleet streams and may interrupt authentication callout availability. Other service containers remain running.

## Approved activation only

From the repository root, after the prerequisites above:

```bash
docker compose -f deploy/compose/docker-compose.yml \
  -f /tmp/ansl-configuration-api-fleet.override.yml \
  --env-file .env --profile app \
  up -d --no-deps --no-build --pull never fleet
```

Fleet startup applies additive `0005_configuration.sql`. No gateway route change is needed: these methods use the existing FleetService prefix. Do not use `make up` for this operation. The shared `orgcs/server:dev` tag remains unchanged; retain the override in future operations to avoid accidentally reverting Fleet.

## Verification after activation

- Fleet becomes healthy; migration ledger contains 0005 and existing migrations remain present.
- With normal valid credentials, `GetRobotConfiguration` and `ValidateRobotConfiguration` return application responses through the gateway instead of HTTP 404.
- Configuration UI loads and its read-only history works. Do not save or restore a real robot's configuration solely as a probe; mutation coverage already ran in an isolated database.
- Check Fleet stream reconnection and users/login availability; confirm other container IDs and NUC process uptime are unchanged.
- Record actual exit codes and HTTP/application outcomes in the project status. Do not mark deployment complete before these checks.

## Rollback

If health or API verification fails, use the same targeted Compose command with `/tmp/ansl-configuration-api-fleet.rollback.yml`. Keep migration 0005, its ledger entry and any saved configuration data: the old binary ignores the additive table. Do not perform a destructive down migration or restore the entire database over unrelated current data.

The prepared `/tmp` artifacts are local and temporary. If absent or altered, recreate and review them from the pinned image IDs above before use. The targeted activation command was executed once after explicit approval; rollback was not needed.
