# Object storage (SeaweedFS, S3 API)

Self-hosted file storage for features that keep files: camera recordings, replay exports, maps, field logs (Stage 11). It always runs in compose (`seaweedfs`), S3 port `127.0.0.1:8333`.

| Variable | Meaning |
|---|---|
| `ORGCS_S3_ENDPOINT` | `seaweedfs:8333` in Docker, `localhost:8333` on the host |
| `ORGCS_S3_ACCESS_KEY` / `ORGCS_S3_SECRET_KEY` | The only credential (`orgcs-backend`). The entrypoint writes the identity file from the environment on every start |
| `ORGCS_S3_BUCKET` | Default bucket, created when a service starts (default `orgcs`) |
| `ORGCS_S3_PUBLIC_ENDPOINT` | If browsers download through another address, presigned URLs are signed for it |

Code: `backend/internal/platform/objstore`, with Put, Get, List, Delete, PresignGet and key checks that block `..`, a leading `/` and control characters. Services get the store through `app.Deps.Store` (nil when not configured).

Rules:
- Objects are **private**. Browsers never get S3 credentials.
- A service checks the caller's permissions and returns a short-lived presigned URL (at most 7 days, usually a few minutes).
- Keys look like `<kind>/<robot_id>/<date>/<name>`, e.g. `recordings/ugv-201/2026-11-20/front-1015.mp4`.

**No service writes files yet.** The infrastructure, the client and the integration test (`TestObjectStore`: put/get/presign/list/delete, unsigned access refused) are ready for Stage 11.

Trying it with the AWS CLI:

```bash
set -a; source .env; set +a
AWS_ACCESS_KEY_ID=$ORGCS_S3_ACCESS_KEY AWS_SECRET_ACCESS_KEY=$ORGCS_S3_SECRET_KEY \
  aws --endpoint-url http://localhost:8333 s3 ls s3://orgcs/
```

Backup: the `orgcs_seaweedfs-data` volume, with `weed backup` or by copying the volume while the container is stopped.
